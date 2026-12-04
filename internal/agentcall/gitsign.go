package agentcall

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// GitSignCall asks Studio to sign a commit or tag with the user's SSH key
// (docs/git-review.md#commit-signing). It stays out of Tools: git asks through its signing
// program, `studio-agent -Y sign`.
var GitSignCall = Tool{agentproto.MethodGitSign,
	"git's signing program asks Studio to sign a commit or tag with the user's SSH key.",
	obj([]string{"namespace", "publicKey", "data"}, map[string]any{
		"namespace": str("The signature's namespace: git", "maxLength", 64),
		"publicKey": str("The key git names, as an authorized_keys line", "maxLength", 16<<10),
		"data":      str("What git signs, base64", "maxLength", 1<<20),
		"dir":       str("The directory git signs in", "maxLength", 500),
	})}

// maxSignData is the most Studio signs (gitreview.maxSignData).
const maxSignData = 512 << 10

// signAnswer is what Studio answers a GitSignCall with.
type signAnswer struct {
	Signature string `json:"signature"`
}

// RunSSHKeygen is the guest agent as git's gpg.ssh.program, which git runs as it would
// ssh-keygen. `-Y sign` asks Studio to sign: git hands it the key it names (a file holding the
// public key, from user.signingkey's "key::" value) and the file to sign, and reads the
// signature from that file's name with .sig added. Everything else, such as git's -Y verify
// and -Y find-principals, runs the real ssh-keygen.
func RunSSHKeygen(ctx context.Context, c Caller, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) < 2 || args[0] != "-Y" || args[1] != "sign" {
		return runSSHKeygen(ctx, args, stdin, stdout, stderr)
	}
	var namespace, keyFile string
	var files []string
	for i := 2; i < len(args); i++ {
		switch a := args[i]; a {
		case "-n", "-f", "-O":
			if i+1 == len(args) {
				return fmt.Errorf("%s needs a value", a)
			}
			switch a {
			case "-n":
				namespace = args[i+1]
			case "-f":
				keyFile = args[i+1]
			}
			i++
		case "-U", "-q":
		default:
			if strings.HasPrefix(a, "-") {
				return fmt.Errorf("Sandbox Studio's signing program doesn't know %s", a)
			}
			files = append(files, a)
		}
	}
	if namespace == "" || keyFile == "" {
		return errors.New("usage: studio-agent -Y sign -n namespace -f key_file [file ...]")
	}
	key, err := readPublicKey(keyFile)
	if err != nil {
		return err
	}
	dir, _ := os.Getwd()
	sign := func(data []byte) (string, error) {
		if len(data) > maxSignData {
			return "", fmt.Errorf("Sandbox Studio signs commits and tags up to %d KB only", maxSignData>>10)
		}
		var answer signAnswer
		err := c.Call(ctx, agentproto.MethodGitSign, map[string]any{"namespace": namespace, "publicKey": key, "data": data, "dir": dir}, &answer)
		return answer.Signature, err
	}
	if len(files) == 0 || len(files) == 1 && files[0] == "-" {
		data, err := io.ReadAll(io.LimitReader(stdin, maxSignData+1))
		if err != nil {
			return err
		}
		sig, err := sign(data)
		if err != nil {
			return err
		}
		_, err = io.WriteString(stdout, sig)
		return err
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		sig, err := sign(data)
		if err != nil {
			return err
		}
		if err := os.WriteFile(f+".sig", []byte(sig), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// readPublicKey reads the public key git names: a file holding it, or a private key's file
// next to its .pub.
func readPublicKey(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	line := strings.TrimSpace(string(data))
	if strings.HasPrefix(line, "-----BEGIN") {
		pub, err := os.ReadFile(path + ".pub")
		if err != nil {
			return "", fmt.Errorf("%s is a private key: Sandbox Studio signs with the user's key on the host; name its public key instead", path)
		}
		line = strings.TrimSpace(string(pub))
	}
	line, _, _ = strings.Cut(line, "\n")
	return line, nil
}

// runSSHKeygen runs the real ssh-keygen with args.
func runSSHKeygen(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	path, err := exec.LookPath("ssh-keygen")
	if err != nil {
		return errors.New("ssh-keygen is not installed: install openssh-client to check SSH signatures")
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	return cmd.Run()
}
