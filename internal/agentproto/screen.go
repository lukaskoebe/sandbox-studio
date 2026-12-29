package agentproto

// The computer's screen: a display for graphical programs, shown in Studio's Screen tab. The
// guest agent runs Selkies on it, which sends the display as video to a page of its own; the tab
// frames that page through the preview proxy.
//
//   - KindScreen (host → guest): the host writes a ScreenRequest line; the guest replies with one
//     Screen line.
const (
	KindScreen = "screen"

	// ScreenPort is the loopback port Selkies serves its page on. It isn't listed as a preview.
	ScreenPort = 17890
	// ScreenDisplay is the DISPLAY of the programs shown on the screen.
	ScreenDisplay = ":20"

	// SelkiesVersion is the release the guest downloads when the screen first starts.
	SelkiesVersion = "2.3.2"
)

// SelkiesChecksums are the SHA-256 of the release's bundles, by the machine name they carry.
var SelkiesChecksums = map[string]string{
	"x86_64":  "781328904f983c90be4971f82d9f4202e6507c5ebc0115eda7a7620a5ef35ae1",
	"aarch64": "31f1e5835a039d2fd0bcb3d91048092c52f35850c501b18680c7db57a361c985",
}

// The screen's states.
const (
	ScreenOff        = "off"
	ScreenInstalling = "installing"
	ScreenStarting   = "starting"
	ScreenOn         = "on"
	ScreenFailed     = "failed"
)

// ScreenRequest is the body of a KindScreen stream. An empty Action only asks how it is.
type ScreenRequest struct {
	Action string `json:"action,omitempty"` // "", "start" or "stop"
}

// Screen is how the computer's screen is.
type Screen struct {
	State string `json:"state"`
	Error string `json:"message,omitempty"` // why it failed; "error" would read as an Error reply
}
