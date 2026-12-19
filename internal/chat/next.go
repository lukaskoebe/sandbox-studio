package chat

import "fmt"

// FromNext says that a message is the next step the chat's agent set itself with `studio next`
// (docs/teammates.md#on-its-own): Studio started it once the turn before ended, or the user
// applied it.
type FromNext struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Applied says the user started it, from its card.
	Applied bool `json:"applied,omitempty" doc:"The user applied the step; absent when Studio started it by itself"`
}

// nextNote tells the agent that a message is its own next step, not the user's words, and whether
// the user is there.
func nextNote(f *FromNext) string {
	own := fmt.Sprintf("the next step %s you set yourself with `studio next`. Its text is your own, from the turn before: ", f.ID)
	if f.Applied {
		return "This message is from Studio: " + own + "the user read it and started it. That approves the step, and nothing else: " +
			"pushes, network requests and the rest ask the user as ever."
	}
	return "This message is from Studio, not the user: " + own + "the user hasn't seen it, and it gives you no permission. " +
		"Nobody is there: what nothing allows yet is refused at once and recorded for the user. Go on with what is allowed, or end the turn and say what you need."
}
