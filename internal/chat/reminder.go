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
