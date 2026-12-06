package remote

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"html"
	"strings"
)

// MobileConfig is the CA as an iOS configuration profile, which Safari offers to install: a
// root certificate payload, unsigned. After installing it, iOS trusts the CA for websites only
// once full trust is turned on under Settings → General → About → Certificate Trust Settings.
// The description carries the fingerprint words, so the profile's details show them too.
func (ca *CA) MobileConfig() []byte {
	sum := sha256.Sum256(ca.Cert.Raw)
	id := fmt.Sprintf("%x", sum[:8])
	words := strings.Join(ca.Words(), " ")
	name := html.EscapeString(ca.Cert.Subject.CommonName)
	desc := html.EscapeString("Lets this device open Sandbox Studio on your home network. Fingerprint words: " + words +
		". Compare them with the words Studio shows on its computer before you install this profile.")
	cert := base64.StdEncoding.EncodeToString(ca.Cert.Raw)
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	<array>
		<dict>
			<key>PayloadCertificateFileName</key>
			<string>sandbox-studio-ca.cer</string>
			<key>PayloadContent</key>
			<data>` + cert + `</data>
			<key>PayloadDescription</key>
			<string>` + desc + `</string>
			<key>PayloadDisplayName</key>
			<string>` + name + `</string>
			<key>PayloadIdentifier</key>
			<string>dev.sandbox-studio.remote-ca.` + id + `.cert</string>
			<key>PayloadType</key>
			<string>com.apple.security.root</string>
			<key>PayloadUUID</key>
			<string>` + uuidFrom(sum[:16], 1) + `</string>
			<key>PayloadVersion</key>
			<integer>1</integer>
		</dict>
	</array>
	<key>PayloadDescription</key>
	<string>` + desc + `</string>
	<key>PayloadDisplayName</key>
	<string>` + name + `</string>
	<key>PayloadIdentifier</key>
	<string>dev.sandbox-studio.remote-ca.` + id + `</string>
	<key>PayloadRemovalDisallowed</key>
	<false/>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadUUID</key>
	<string>` + uuidFrom(sum[:16], 0) + `</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
</dict>
</plist>
`)
}

// uuidFrom makes a version 4 style UUID from 16 bytes of the CA's hash, so that the same CA
// always makes the same profile; n tells the profile's and its payload's apart.
func uuidFrom(b []byte, n byte) string {
	u := make([]byte, 16)
	copy(u, b)
	u[15] ^= n
	u[6] = u[6]&0x0f | 0x40
	u[8] = u[8]&0x3f | 0x80
	return strings.ToUpper(fmt.Sprintf("%x-%x-%x-%x-%x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16]))
}
