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

// MethodScreen is the call of `studio screen`. The guest agent answers it itself, as the screen is
// in the computer; Studio never sees it.
const MethodScreen = "screen"

// ScreenCall is the arguments of MethodScreen.
type ScreenCall struct {
	// Action is "start", "stop", "status", "run", or an action on the screen: "screenshot",
	// "left_click", "right_click", "middle_click", "double_click", "triple_click", "mouse_move",
	// "left_click_drag", "type", "key", "scroll" or "wait_for_change".
	Action string `json:"action"`
	// Args and Dir are the program that "run" starts, and where.
	Args []string `json:"args,omitempty"`
	Dir  string   `json:"dir,omitempty"`
	// At and From are points of the last screenshot: where to act, and where a drag starts.
	At   []int `json:"at,omitempty"`
	From []int `json:"from,omitempty"`
	// Region is the part of the last screenshot to look at in full detail: left, top, right, bottom.
	Region []int `json:"region,omitempty"`
	// Text is what to type, the key to press, or the keys held during a click or scroll.
	Text      string  `json:"text,omitempty"`
	Direction string  `json:"direction,omitempty"`
	Amount    int     `json:"amount,omitempty"`
	Seconds   float64 `json:"seconds,omitempty"`
}

// ScreenReply is what a ScreenCall gives.
type ScreenReply struct {
	Screen
	Data   []byte `json:"data,omitempty"` // a screenshot
	Type   string `json:"type,omitempty"` // its media type
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
	Change string `json:"change,omitempty"` // of wait_for_change: "changed", "continuous_change", "unchanged"
}
