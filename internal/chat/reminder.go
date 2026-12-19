package chat

import (
	"fmt"
	"strings"
	"time"
)

// FromReminder says which of the agent's reminders a message is: the note it left for itself
// with `studio remind`, which Studio writes into the chat at its time
// (docs/design/scheduled-tasks.md#reminders).
type FromReminder struct {
	ID    string    `json:"id"`
	SetAt time.Time `json:"setAt" doc:"When the agent set it"`
	// IDs are all the reminders a message carries, when several came due together: one wake
	// with each note.
	IDs []string `json:"ids,omitempty" doc:"All the reminders the message carries, when several came due together"`
}

// DueReminder is one note of a reminder message.
type DueReminder struct {
	Note  string
	SetAt time.Time
}

// RemindersText is the message for reminders that came due together: ReminderText for one,
// a line per note for several.
func RemindersText(list []DueReminder, now time.Time) string {
	if len(list) == 1 {
		return ReminderText(list[0].Note, list[0].SetAt, now)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d reminders you set came due:", len(list))
	for _, r := range list {
		fmt.Fprintf(&b, "\n- Set %s: %s", setWhen(r.SetAt, now), r.Note)
	}
	return b.String()
}

// setWhen is when a reminder was set: "at 14:05", with the day when it was another.
func setWhen(setAt, now time.Time) string {
	setAt, now = setAt.In(time.Local), now.In(time.Local)
	when := "at " + setAt.Format("15:04")
	if setAt.Format(time.DateOnly) != now.Format(time.DateOnly) {
		when = "on " + setAt.Format("Mon 2 Jan") + " at " + setAt.Format("15:04")
	}
	return when
}

// ReminderText is a reminder's message as the chat shows it: "Reminder you set at 14:05:
// check the deploy", with the day when it was set on another.
func ReminderText(note string, setAt, now time.Time) string {
	return fmt.Sprintf("Reminder you set %s: %s", setWhen(setAt, now), note)
}

// reminderNote tells the agent that a message is its own reminder, which Studio sends, not
// the user's words.
func reminderNote(f *FromReminder) string {
	if len(f.IDs) > 1 {
		return fmt.Sprintf("This message is from Studio, not the user: the reminders %s you set with `studio remind`, which came due together. "+
			"Their notes are your own, from then; check what each asks before you act on it: things may have moved since, and another chat of yours may have done it (`studio chats`).", strings.Join(f.IDs, ", "))
	}
	return fmt.Sprintf("This message is from Studio, not the user: the reminder %s you set with `studio remind`. Its note is your own, "+
		"from then; check what it asks before you act on it: things may have moved since, and another chat of yours may have done it (`studio chats`).", f.ID)
}

// FromSuggestion says which of the agent's suggested changes a message answers: the user
// declined it, and the text is their note on it, which Studio writes into the chat the agent
// suggested it in (docs/agent-cli.md#suggested-changes). With Call it answers an MCP call the
// user denied after the agent had stopped waiting for it (docs/mcp.md#reviewing-a-call).
type FromSuggestion struct {
	ID    string `json:"id" doc:"The suggestion's approval, or the call's"`
	Title string `json:"title" doc:"What the agent suggested, such as Allow api.example.com:443 for web-app; for a call, its tool and server"`
	Call  bool   `json:"call,omitempty" doc:"The note is on an MCP call the user denied, not on a suggested change"`
	Next  bool   `json:"next,omitempty" doc:"The note is on a next step the agent proposed, not on a suggested change"`
}

// suggestionNote tells the agent that a message is the user's note on declining its
// suggestion, which Studio sends.
func suggestionNote(f *FromSuggestion) string {
	if f.Call {
		return fmt.Sprintf("This message is from Studio: the user denied your call %s (%s), which was queued for their review, and what follows is their note on it, in their words. "+
			"The call did not run. Don't make it again as it was; do what the note says.", f.ID, f.Title)
	}
	if f.Next {
		return fmt.Sprintf("This message is from Studio: the user declined the next step you proposed (%s), and what follows is their note on it, in their words. "+
			"Don't propose the same step again unless they ask for it.", f.Title)
	}
	return fmt.Sprintf("This message is from Studio: the user declined your suggested change %s (%s), and what follows is their note on it, in their words. "+
		"Nothing changed. Don't suggest the same change again unless they ask for it.", f.ID, f.Title)
}
