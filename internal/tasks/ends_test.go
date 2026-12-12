package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

func TestScheduleEnds(t *testing.T) {
	daily := store.TaskSchedule{Repeat: store.RepeatDays, Days: []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}, Time: "09:00"}
	mon := time.Date(2026, 10, 19, 8, 0, 0, 0, time.Local)

	until := daily
	until.Until = "2026-10-20"
	if got := Next(until, "", mon); !got.Equal(time.Date(2026, 10, 19, 9, 0, 0, 0, time.Local)) {
		t.Errorf("before the last day: %v", got)
	}
	if got := Next(until, "", mon.Add(26*time.Hour)); !got.IsZero() {
		t.Errorf("after the last day's run: %v", got)
	}

	runs := daily
	runs.Runs = 3
	if NextRun(&runs, "", 2, mon) == nil || NextRun(&runs, "", 3, mon) != nil {
		t.Error("a schedule of 3 runs: the next run after 2 and after 3")
	}

	for _, bad := range []store.TaskSchedule{
		{Repeat: store.RepeatDays, Days: []string{"mon"}, Time: "09:00", Until: "next week"},
		{Repeat: store.RepeatDays, Days: []string{"mon"}, Time: "09:00", Runs: MaxRuns + 1},
		{Repeat: store.RepeatDays, Days: []string{"mon"}, Time: "09:00", Runs: -1},
	} {
		if err := CheckSchedule(bad); !errors.Is(err, teammates.ErrInvalid) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if Ends(daily) || !Ends(until) || !Ends(runs) || !Ends(store.TaskSchedule{Repeat: store.RepeatOnce}) {
		t.Error("Ends")
	}
	// A schedule that runs once ends by itself: it keeps no other end.
	once := normalizeSchedule(store.TaskSchedule{Repeat: store.RepeatOnce, Date: "2026-10-20", Time: "09:00", Until: "2026-10-30", Runs: 4, Quiet: true})
	if once.Until != "" || once.Runs != 0 || !once.Quiet {
		t.Errorf("once: %+v", once)
	}
	// Runs continue one thread by default: same is kept as nothing, new as itself.
	if s := normalizeSchedule(store.TaskSchedule{Repeat: store.RepeatHours, EveryHours: 1, FromHour: 9, ToHour: 17, Thread: "same"}); s.Thread != "" {
		t.Errorf("same: %+v", s)
	}
	if err := CheckSchedule(store.TaskSchedule{Repeat: store.RepeatHours, EveryHours: 1, FromHour: 9, ToHour: 17, Thread: "own"}); err == nil {
		t.Error("thread own was taken")
	}
}

// A PUT keeps what it leaves out: the fields, and a schedule's end and quiet, which older
// clients don't send.
func TestMergeKeepsWhatAPutLeavesOut(t *testing.T) {
	old := store.Task{Title: "Digest", Details: "Read the inbox", Due: "2026-10-30", Status: store.TaskInProgress, SandboxID: "sb1",
		Schedule: &store.TaskSchedule{Repeat: store.RepeatDays, Days: []string{"mon"}, Time: "09:00", Until: "2026-12-01", Runs: 5, Quiet: true,
			Thread: store.ThreadNew}}
	put := func(body string) TaskInput {
		t.Helper()
		var in TaskInput
		var sent map[string]json.RawMessage
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(body), &sent); err != nil {
			t.Fatal(err)
		}
		return Merge(old, in, sent)
	}

	in := put(`{"title": "Digest, daily"}`)
	if in.Title != "Digest, daily" || in.Details != old.Details || in.Due != old.Due || in.Status != old.Status || in.SandboxID != "sb1" ||
		in.Schedule == nil || in.Schedule.Until == "" || in.Schedule.Runs != 5 || !in.Schedule.Quiet {
		t.Fatalf("title only: %+v %+v", in, in.Schedule)
	}
	if in.Schedule == old.Schedule {
		t.Fatal("the kept schedule is the old one's, not a copy")
	}
	// An older page sends the schedule it knows: the end and quiet stay.
	in = put(`{"title": "Digest", "details": "", "schedule": {"repeat": "days", "days": ["tue"], "time": "10:00"}}`)
	if in.Details != "" || in.Schedule.Days[0] != "tue" || in.Schedule.Until != "2026-12-01" || in.Schedule.Runs != 5 || !in.Schedule.Quiet ||
		in.Schedule.Thread != store.ThreadNew {
		t.Fatalf("older page: %+v %+v", in, in.Schedule)
	}
	// A client that knows them sends them, empty to clear.
	in = put(`{"title": "Digest", "schedule": {"repeat": "days", "days": ["tue"], "time": "10:00", "until": "", "runs": 0, "quiet": false, "thread": "same"}}`)
	if in.Schedule.Until != "" || in.Schedule.Runs != 0 || in.Schedule.Quiet || in.Schedule.Thread != store.ThreadSame {
		t.Fatalf("cleared: %+v", in.Schedule)
	}
	in = put(`{"title": "Digest", "removeSchedule": true}`)
	if in.Schedule != nil || in.SandboxID != "" {
		t.Fatalf("removed: %+v", in)
	}
}

// A changed schedule keeps its count of runs; a new one counts from none.
func TestTheRunCountStaysWithTheSchedule(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.svc.Now = func() time.Time { return time.Date(2026, 10, 19, 8, 0, 0, 0, time.Local) }
	sched := &store.TaskSchedule{Repeat: store.RepeatDays, Days: []string{"mon"}, Time: "09:00", Runs: 3}
	task, err := f.svc.Create(ctx, f.env.ID, f.iris.ID, store.TaskByUser, TaskInput{Title: "Digest", Schedule: sched})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.ClaimTaskRun(ctx, f.env.ID, task.ID, *task.NextRunAt, nil); err != nil {
		t.Fatal(err)
	}
	later := *sched
	later.Time = "10:00"
	task, err = f.svc.Update(ctx, f.env.ID, f.iris.ID, task.ID, TaskInput{Title: "Digest", Status: store.TaskOpen, Schedule: &later})
	if err != nil || task.ScheduleRuns != 1 || task.NextRunAt == nil {
		t.Fatalf("changed: %+v (%v)", task, err)
	}
	if task, err = f.svc.Update(ctx, f.env.ID, f.iris.ID, task.ID, TaskInput{Title: "Digest", Status: store.TaskOpen}); err != nil {
		t.Fatal(err)
	}
	if task, err = f.svc.Update(ctx, f.env.ID, f.iris.ID, task.ID, TaskInput{Title: "Digest", Status: store.TaskOpen, Schedule: &later}); err != nil || task.ScheduleRuns != 0 {
		t.Fatalf("a new schedule: %+v (%v)", task, err)
	}
}
