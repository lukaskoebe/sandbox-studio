package gitreview

import (
	"bytes"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Commit signing (docs/git-review.md#commit-signing): git in a sandbox signs the commits it
// makes in the user's name with the user's SSH key, through Studio. Its gpg.ssh.program is the
// guest agent, which hands Studio what git signs. Studio checks that it is a commit or a tag in
// the user's name, from a sandbox of the user's own or of a teammate that commits as the user,
// has the host's SSH agent sign it as an SSH signature in git's namespace, and records it in
// Activity. The agent never reaches the sandbox, and a signature for git can't log in anywhere.

// KindSign is a signature Studio made for a sandbox's git: an Activity record, decided when it
// is made.
const KindSign = "git.sign"

// signNamespace is the only SSH signature namespace Studio signs in: git's.
const signNamespace = "git"

// maxSignData bounds what Studio signs: a commit or tag object, message included.
const maxSignData = 512 << 10

// signTimeout is how long the agent may take to sign, a hardware key's touch or a password
// manager's prompt included. It stays under the guest's two-minute wait for the answer.
const signTimeout = 100 * time.Second

// signingSetting is the setting key of an environment's commit signing.
func signingSetting(envID string) string { return "git-signing/" + envID }

// Signing is an environment's commit signing.
type Signing struct {
	Enabled     bool   `json:"enabled" doc:"Commits made in the user's name in computers are signed with the key"`
	PublicKey   string `json:"publicKey,omitempty" doc:"The key, as an authorized_keys line without its comment"`
	Fingerprint string `json:"fingerprint,omitempty" doc:"The key's SHA256 fingerprint"`
	Comment     string `json:"comment,omitempty" doc:"The key's comment in the agent when it was chosen"`
}

// ErrSigningKey is a signing key Studio can't use: none chosen, or not in the SSH agent.
var ErrSigningKey = errors.New("signing key")

// Signing reads an environment's commit signing; it is off until the user turns it on.
func (s *Service) Signing(ctx context.Context, envID string) (Signing, error) {
	raw, err := s.Store.Setting(ctx, signingSetting(envID))
	if errors.Is(err, store.ErrNotFound) || err == nil && len(raw) == 0 {
		return Signing{}, nil
	}
	if err != nil {
		return Signing{}, err
	}
	var v Signing
	if err := json.Unmarshal(raw, &v); err != nil {
		return Signing{}, fmt.Errorf("commit signing setting: %w", err)
	}
	return v, nil
}

// SigningKey is the key a sandbox's git config names for signing, as git's literal key
// ("key::" and the authorized_keys line); empty while signing is off.
func (s *Service) SigningKey(ctx context.Context, envID string) string {
	v, err := s.Signing(ctx, envID)
	if err != nil || !v.Enabled || v.PublicKey == "" {
		return ""
	}
	return v.PublicKey
}

// SetSigning turns commit signing on or off. A fingerprint chooses the key from those the SSH
// agent holds now; without one the chosen key stays. The sandboxes of the environment get
// their git config again, so the change reaches running ones.
func (s *Service) SetSigning(ctx context.Context, envID string, enabled bool, fingerprint string) (Signing, error) {
	v, err := s.Signing(ctx, envID)
	if err != nil {
		return Signing{}, err
	}
	if fingerprint != "" && fingerprint != v.Fingerprint {
		k, err := s.agentKey(ctx, func(k *agent.Key) bool { return ssh.FingerprintSHA256(k) == fingerprint })
		if err != nil {
			return Signing{}, err
		}
		v.PublicKey = authorizedKey(k)
		v.Fingerprint, v.Comment = fingerprint, k.Comment
	}
	if enabled && v.PublicKey == "" {
		return Signing{}, fmt.Errorf("%w: choose the key to sign with", ErrSigningKey)
	}
	v.Enabled = enabled
	raw, err := json.Marshal(v)
	if err != nil {
		return Signing{}, err
	}
	if err := s.Store.SetSetting(ctx, signingSetting(envID), raw); err != nil {
		return Signing{}, err
	}
	if s.Bus != nil {
		// The sandboxes' git config follows the teammates' (sandboxes.Manager.FollowEnvironments).
		s.Bus.Publish(events.Event{Topic: events.TopicTeammates, EnvironmentID: envID})
	}
	return v, nil
}

// agentKey finds a key in the host's SSH agent.
func (s *Service) agentKey(ctx context.Context, match func(*agent.Key) bool) (*agent.Key, error) {
	conn, err := s.dialAgent(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	keys, err := agent.NewClient(conn).List()
	if err != nil {
		return nil, fmt.Errorf("%w: the agent did not list its keys: %s", ErrNoAgent, err)
	}
	for _, k := range keys {
		if match(k) {
			return k, nil
		}
	}
	return nil, fmt.Errorf("%w: the SSH agent doesn't hold it; add it with ssh-add", ErrSigningKey)
}

// authorizedKey is k as an authorized_keys line without its comment.
func authorizedKey(k ssh.PublicKey) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))
}

// SignPayload is what a git.sign record shows.
type SignPayload struct {
	TeammateID   string `json:"teammateId,omitempty"`
	TeammateName string `json:"teammateName,omitempty"`
	SandboxID    string `json:"sandboxId"`
	SandboxName  string `json:"sandboxName"`
	Object       string `json:"object" enum:"commit,tag" doc:"What git signed"`
	Summary      string `json:"summary" doc:"The first line of its message"`
	Dir          string `json:"dir,omitempty" doc:"The directory git signed in, as the sandbox told it"`
	Fingerprint  string `json:"fingerprint" doc:"The SHA256 fingerprint of the key that signed"`
}

// SignAnswer is the git_sign answer: the armored SSH signature, which the helper writes where
// git reads it.
type SignAnswer struct {
	Signature string `json:"signature"`
}

// sign answers git's signing program in a sandbox (`studio-agent -Y sign`).
func (s *Service) sign(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var in struct {
		Namespace string `json:"namespace"`
		PublicKey string `json:"publicKey"`
		Data      []byte `json:"data"`
		Dir       string `json:"dir"`
	}
	if err := decodeArgs(params, &in); err != nil {
		return nil, err
	}
	set, err := s.Signing(ctx, sb.EnvironmentID)
	if err != nil {
		return nil, err
	}
	if !set.Enabled || set.PublicKey == "" {
		return nil, integrations.ToolError("Sandbox Studio: commit signing is off. The user turns it on in Settings → Git forges.")
	}
	if in.Namespace != signNamespace {
		return nil, integrations.ToolError("Sandbox Studio signs for git only, not in the namespace %q.", in.Namespace)
	}
	want, _, _, _, err := ssh.ParseAuthorizedKey([]byte(set.PublicKey))
	if err != nil {
		return nil, fmt.Errorf("commit signing key: %w", err)
	}
	if got, _, _, _, err := ssh.ParseAuthorizedKey([]byte(in.PublicKey)); err != nil || !bytes.Equal(got.Marshal(), want.Marshal()) {
		return nil, integrations.ToolError("Sandbox Studio signs with the user's key %s only: set user.signingkey back to it, or unset it.", set.Fingerprint)
	}
	if len(in.Data) > maxSignData {
		return nil, integrations.ToolError("Sandbox Studio signs commits and tags up to %d KB only.", maxSignData>>10)
	}
	obj, err := parseSigned(in.Data)
	if err != nil {
		return nil, integrations.ToolError("Sandbox Studio signs git commits and tags only: %v.", err)
	}
	p := SignPayload{SandboxID: sb.ID, SandboxName: sb.Name, Object: obj.kind, Summary: obj.summary, Fingerprint: set.Fingerprint}
	if len(in.Dir) <= 500 && utf8.ValidString(in.Dir) && !strings.ContainsFunc(in.Dir, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		p.Dir = in.Dir
	}
	who := sb.Name
	if sb.TeammateID != "" {
		tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
		if err != nil {
			return nil, err
		}
		if !tm.UseHostGitIdentity {
			return nil, integrations.ToolError("Sandbox Studio signs only for teammates that commit as the user; %s commits under its own name.", tm.Name)
		}
		p.TeammateID, p.TeammateName, who = tm.ID, tm.Name, tm.Name
	}
	email := ""
	if s.HostEmail != nil {
		email = s.HostEmail(ctx)
	}
	if email == "" {
		return nil, integrations.ToolError("Sandbox Studio can't read the user's git email on the host (git config --global user.email), so it signs nothing.")
	}
	if !strings.EqualFold(obj.email, email) {
		return nil, integrations.ToolError("Sandbox Studio signs only what is in the user's name: this %s's %s is <%s>, not <%s>.", obj.kind, obj.role, obj.email, email)
	}

	sig, err := s.sshSign(ctx, want, in.Data)
	if err != nil {
		if errors.Is(err, ErrNoAgent) || errors.Is(err, ErrSigningKey) {
			return nil, integrations.ToolError("Sandbox Studio could not sign: %v. The user can fix it on the host.", err)
		}
		return nil, integrations.ToolError("Sandbox Studio could not sign: the SSH agent refused (%v). It may have asked the user to confirm.", err)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	// The record is Activity's; the signature stands without it.
	if _, err := s.Store.RecordDecided(ctx, store.Approval{
		EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, Kind: KindSign,
		Subject: fmt.Sprintf("%s signed the %s %q", who, obj.kind, obj.summary), Payload: raw,
	}, store.StatusApproved, ""); err != nil {
		s.log().Error("git signing: record", "sandbox", sb.Name, "err", err)
	}
	s.log().Info("git signing: signed", "sandbox", sb.Name, "object", obj.kind, "key", set.Fingerprint)
	return SignAnswer{Signature: sig}, nil
}

// signedObject is what Studio learned of an object git asks it to sign.
type signedObject struct {
	kind    string // commit or tag
	role    string // committer or tagger
	email   string
	summary string
}

// parseSigned reads a commit or tag object as git hands it to its signing program: headers up
// to an empty line, then the message.
func parseSigned(data []byte) (signedObject, error) {
	head, msg, _ := bytes.Cut(data, []byte("\n\n"))
	lines := strings.Split(string(head), "\n")
	var o signedObject
	switch {
	case hasHashHeader(lines[0], "tree "):
		o.kind, o.role = "commit", "committer"
	case hasHashHeader(lines[0], "object "):
		o.kind, o.role = "tag", "tagger"
	default:
		return o, errors.New("this is neither")
	}
	found := false
	for _, l := range lines[1:] {
		rest, ok := strings.CutPrefix(l, o.role+" ")
		if !ok {
			continue
		}
		if found {
			return o, fmt.Errorf("it names two %ss", o.role)
		}
		found = true
		_, after, ok1 := strings.Cut(rest, "<")
		email, _, ok2 := strings.Cut(after, ">")
		if !ok1 || !ok2 || email == "" {
			return o, fmt.Errorf("its %s has no email", o.role)
		}
		o.email = email
	}
	if !found {
		return o, fmt.Errorf("it names no %s", o.role)
	}
	for l := range strings.SplitSeq(string(msg), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			o.summary = l
			break
		}
	}
	if r := []rune(o.summary); len(r) > 100 {
		o.summary = string(r[:99]) + "…"
	}
	return o, nil
}

// hasHashHeader reports whether line is the header name followed by an object ID.
func hasHashHeader(line, name string) bool {
	id, ok := strings.CutPrefix(line, name)
	if !ok || len(id) != 40 && len(id) != 64 {
		return false
	}
	return !strings.ContainsFunc(id, func(r rune) bool { return (r < '0' || r > '9') && (r < 'a' || r > 'f') })
}

// sshSign has the host's SSH agent sign data with key as an SSH signature in git's
// namespace (OpenSSH's PROTOCOL.sshsig), armored as `ssh-keygen -Y sign` writes it.
func (s *Service) sshSign(ctx context.Context, key ssh.PublicKey, data []byte) (string, error) {
	conn, err := s.dialAgent(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(signTimeout))
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	ag := agent.NewClient(conn)
	keys, err := ag.List()
	if err != nil {
		return "", fmt.Errorf("%w: the agent did not list its keys: %s", ErrNoAgent, err)
	}
	var found ssh.PublicKey
	for _, k := range keys {
		if bytes.Equal(k.Marshal(), key.Marshal()) {
			found = k
			break
		}
	}
	if found == nil {
		return "", fmt.Errorf("%w: the SSH agent no longer holds %s; add it with ssh-add", ErrSigningKey, ssh.FingerprintSHA256(key))
	}
	return SSHSignature(func(msg []byte) (*ssh.Signature, error) {
		var flags agent.SignatureFlags
		if key.Type() == ssh.KeyAlgoRSA {
			flags = agent.SignatureFlagRsaSha512 // as ssh-keygen signs with an RSA key
		}
		return ag.SignWithFlags(found, msg, flags)
	}, key, signNamespace, data)
}

// SSHSignature is data's SSH signature in namespace by key, armored, with sign making the
// signature itself. Its hash is SHA-512, as ssh-keygen's.
func SSHSignature(sign func([]byte) (*ssh.Signature, error), key ssh.PublicKey, namespace string, data []byte) (string, error) {
	const magic = "SSHSIG"
	digest := sha512.Sum512(data)
	signed := append([]byte(magic), ssh.Marshal(struct {
		Namespace string
		Reserved  string
		Hash      string
		Digest    []byte
	}{namespace, "", "sha512", digest[:]})...)
	sig, err := sign(signed)
	if err != nil {
		return "", err
	}
	blob := append([]byte(magic), ssh.Marshal(struct {
		Version   uint32
		PublicKey []byte
		Namespace string
		Reserved  string
		Hash      string
		Signature []byte
	}{1, key.Marshal(), namespace, "", "sha512", ssh.Marshal(sig)})...)
	enc := base64.StdEncoding.EncodeToString(blob)
	var b strings.Builder
	b.WriteString("-----BEGIN SSH SIGNATURE-----\n")
	for len(enc) > 70 {
		b.WriteString(enc[:70] + "\n")
		enc = enc[70:]
	}
	b.WriteString(enc + "\n-----END SSH SIGNATURE-----\n")
	return b.String(), nil
}
