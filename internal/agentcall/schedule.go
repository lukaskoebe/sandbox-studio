package agentcall

import (
	"maps"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// Schedules an agent proposes for its tasks, and reminders it sets for itself
// (docs/agent-cli.md#schedules-and-reminders). internal/tasks serves task_schedule and the
// schedule task_create takes; internal/reminders serves remind.

// scheduleProps are a schedule's fields as task_create and task_schedule take them: flat, so
// `studio task create` and `studio task schedule` take them as flags.
func scheduleProps() map[string]any {
	return map[string]any{
		"repeat": str("When the task runs, in its thread: once (with date and time), days (with days and time) or hours "+
			"(with every_hours). The schedule waits for the user's approval", "enum", []string{"once", "days", "hours"}),
		"date":        str("once: the day, YYYY-MM-DD", "maxLength", 10),
		"time":        str("once and days: HH:MM in Studio's local time, which `studio info` and the answer show", "maxLength", 5),
		"days":        str("days: weekdays as mon,tue,wed,thu,fri,sat,sun, or weekdays or daily", "maxLength", 64),
		"every_hours": map[string]any{"type": "integer", "minimum": 1, "maximum": 24, "description": "hours: the hours between runs"},
		"from_hour":   map[string]any{"type": "integer", "minimum": 0, "maximum": 23, "description": "hours: the local hour of the first run; default 0"},
		"to_hour":     map[string]any{"type": "integer", "minimum": 1, "maximum": 24, "description": "hours: the local hour the runs stop before; default 24"},
		"until": str("The last day it runs, YYYY-MM-DD. A schedule you propose ends: give until or runs, unless it runs once",
			"maxLength", 10),
		"runs":   map[string]any{"type": "integer", "minimum": 1, "maximum": 1000, "description": "How many runs it starts before it ends"},
		"quiet":  map[string]any{"type": "boolean", "description": "Only tell the user when a run changed something: a run that raised no card, made no write call, pushed nothing and changed no files isn't news"},
		"model":  str("The model the runs start on: one your teammate offers in chats; default your default model", "maxLength", 200),
		"reason": str("One or two sentences for the user's card: why the task should run on this schedule", "maxLength", 500),
	}
}

// taskCreateProps are task_create's: the task, and optionally a schedule to propose for it.
func taskCreateProps() map[string]any {
	props := map[string]any{
		"title":   str("What to do, in one line", "maxLength", 200),
		"details": str("Markdown: context, steps, what done means", "maxLength", 8192),
		"due":     str("A day, YYYY-MM-DD", "maxLength", 10),
	}
	maps.Copy(props, scheduleProps())
	return props
}

// TaskScheduleTool proposes a schedule for one of the agent's tasks, or taking one away.
var TaskScheduleTool = Tool{agentproto.MethodTaskSchedule,
	"Propose a schedule for one of your tasks: Studio runs it at those times on this computer, each run in the task's one thread, which keeps the conversation of the runs before. " +
		"Nothing changes yet: the user sees the whole task, the schedule in Studio's time, its end and this computer on a card, and allows " +
		"or declines it; a proposal replaces the task's one still waiting. It ends, and is pinned to this computer. A schedule the user " +
		"set changes only this way, as a proposal that shows it before and after. With remove, takes the schedule away: at once if " +
		"you set it, else on the user's approval. The call answers at once with \"awaiting approval\" and the approval ID; " +
		"approval_status says what became of it.",
	obj([]string{"task_id"}, func() map[string]any {
		props := scheduleProps()
		props["task_id"] = str("A task ID from tasks_list")
		props["remove"] = map[string]any{"type": "boolean", "description": "Take the task's schedule away instead"}
		return props
	}())}

// RemindTool adds a reminder: Studio writes the note into this chat once, at its time. It
// lists, replaces and cancels them too.
var RemindTool = Tool{agentproto.MethodRemind,
	"Remind yourself, in this chat, once: Studio writes the note into it at that time, as its own message (\"Reminder you set at 14:05: " +
		"check the deploy\"), after a turn that runs then, starting the computer if it is off. Use it instead of sleeping to wait for " +
		"something slow. Give in (20m, 2h, 1h30m, 3d) or at (RFC 3339, or HH:MM for the next such time in Studio's local time): at least a " +
		"minute ahead, at most 7 days. A chat holds up to 20 reminders, each with its own ID, time and note: a new one adds to them, and " +
		"the answer lists the chat's pending ones, and under elsewhere those of your other chats, so you don't set one twice; reminders due at the same time come in one message. With replace, a new one takes " +
		"the place of that pending one; with cancel, drops the reminder of that ID, or all; with none of these, lists them. " +
		"The answer gives the times in Studio's local time. A chat handed to the terminal or deleted drops its reminders.",
	obj(nil, map[string]any{
		"note":    str("What to remind yourself of, as you'd say it to yourself later", "maxLength", 1000),
		"in":      str("How long from now: 20m, 2h, 1h30m, 3d", "maxLength", 16),
		"at":      str("When: RFC 3339 (2026-10-19T14:30:00+02:00), or HH:MM in Studio's local time", "maxLength", 40),
		"cancel":  str("Drop this chat's reminder of this ID instead, or all of them with all", "maxLength", 40),
		"replace": str("The ID of this chat's pending reminder the new one replaces", "maxLength", 40),
	})}

func init() {
	Tools = append(Tools, TaskScheduleTool)
	CLITools = append(CLITools, RemindTool)
}
