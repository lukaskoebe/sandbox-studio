package chat

import (
	"fmt"
	"time"
)

// FromReminder says which of the agent's reminders a message is: the note it left for itself
// with `studio remind`, which Studio writes into the chat at its time
// (docs/design/scheduled-tasks.md#reminders).
type FromReminder struct {
	ID    string    `json:"id"`
	SetAt time.Time `json:"setAt" doc:"When the agent set it"`
}

// ReminderText is a reminder's message as the chat shows it: "Reminder you set at 14:05:
// check the deploy", with the day when it was set on another.
func ReminderText(note string, setAt, now time.Time) string {
	setAt, now = setAt.In(time.Local), now.In(time.Local)
	when := "at " + setAt.Format("15:04")
	if setAt.Format(time.DateOnly) != now.Format(time.DateOnly) {
		when = "on " + setAt.Format("Mon 2 Jan") + " at " + setAt.Format("15:04")
	}
	return fmt.Sprintf("Reminder you set %s: %s", when, note)
}

// reminderNote tells the agent that a message is its own reminder, which Studio sends, not
// the user's words.
func reminderNote(f *FromReminder) string {
	return fmt.Sprintf("This message is from Studio, not the user: the reminder %s you set with `studio remind`. Its note is your own, "+
		"from then; check what it asks before you act on it, as things may have moved since.", f.ID)
}

// FromSuggestion says which of the agent's suggested changes a message answers: the user
// declined it, and the text is their note on it, which Studio writes into the chat the agent
// suggested it in (docs/agent-cli.md#suggested-changes).
type FromSuggestion struct {
	ID    string `json:"id" doc:"The suggestion's approval"`
	Title string `json:"title" doc:"What the agent suggested, such as Allow api.example.com:443 for web-app"`
}

// suggestionNote tells the agent that a message is the user's note on declining its
// suggestion, which Studio sends.
func suggestionNote(f *FromSuggestion) string {
	return fmt.Sprintf("This message is from Studio: the user declined your suggested change %s (%s), and what follows is their note on it, in their words. "+
		"Nothing changed. Don't suggest the same change again unless they ask for it.", f.ID, f.Title)
}
