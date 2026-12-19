package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestJobs(t *testing.T) {
	ctx := context.Background()
	s, work, _ := openTeammateStore(t)
	sb, err := s.CreateSandbox(ctx, Sandbox{EnvironmentID: work.ID, Name: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateSandbox(ctx, Sandbox{EnvironmentID: work.ID, Name: "other"})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1_800_000_000, 0)
	add := func(id, sandbox, name, chat string, started time.Time) Job {
		t.Helper()
		j := Job{ID: id, EnvironmentID: work.ID, SandboxID: sandbox, Name: name, Command: []string{"npm", "run", "dev"}, Dir: "/workspace",
			Port: 3000, ChatID: chat, TeammateID: "t1", StartedAt: started}
		if err := s.CreateJob(ctx, j); err != nil {
			t.Fatal(err)
		}
		return j
	}
	add("j1", sb.ID, "dev", "c1", at)
	add("j2", sb.ID, "test", "c1", at.Add(time.Minute))
	add("j3", other.ID, "dev", "c2", at.Add(2*time.Minute))

	j, err := s.Job(ctx, work.ID, "j1")
	if err != nil {
		t.Fatal(err)
	}
	if !j.Running() || !slices.Equal(j.Command, []string{"npm", "run", "dev"}) || j.Port != 3000 || j.ChatID != "c1" || !j.StartedAt.Equal(at) || !j.EndedAt.IsZero() {
		t.Fatalf("job = %+v", j)
	}

	// A job ends once.
	if ok, err := s.EndJob(ctx, "j2", JobEnd{State: JobExited, ExitCode: 2, At: at.Add(3 * time.Minute)}); err != nil || !ok {
		t.Fatalf("end = %v, %v", ok, err)
	}
	if ok, _ := s.EndJob(ctx, "j2", JobEnd{State: JobStopped, StoppedBy: JobByUser, At: at.Add(4 * time.Minute)}); ok {
		t.Fatal("an ended job ended again")
	}
	j, _ = s.Job(ctx, work.ID, "j2")
	if j.State != JobExited || j.ExitCode != 2 || !j.EndedAt.Equal(at.Add(3*time.Minute)) {
		t.Fatalf("ended job = %+v", j)
	}

	// Lists: running first, newest first.
	list, err := s.Jobs(ctx, work.ID, JobFilter{SandboxID: sb.ID}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != "j1" || list[1].ID != "j2" {
		t.Fatalf("computer's jobs = %+v", list)
	}
	list, _ = s.Jobs(ctx, work.ID, JobFilter{ChatID: "c1", Running: true}, 10)
	if len(list) != 1 || list[0].ID != "j1" {
		t.Fatalf("chat's running jobs = %+v", list)
	}
	list, _ = s.Jobs(ctx, work.ID, JobFilter{Since: at.Add(5 * time.Minute)}, 10)
	if len(list) != 2 || list[0].ID != "j3" {
		t.Fatalf("jobs since = %+v", list)
	}
	running, _ := s.RunningJobs(ctx, "")
	if len(running) != 2 {
		t.Fatalf("running = %+v", running)
	}
	running, _ = s.RunningJobs(ctx, other.ID)
	if len(running) != 1 || running[0].ID != "j3" {
		t.Fatalf("running of a computer = %+v", running)
	}

	// By name: a running one first, then the newest.
	add("j4", sb.ID, "test", "c1", at.Add(10*time.Minute))
	byName, err := s.SandboxJob(ctx, sb.ID, "test")
	if err != nil || byName.ID != "j4" {
		t.Fatalf("by name = %+v, %v", byName, err)
	}
	if _, err := s.EndJob(ctx, "j4", JobEnd{State: JobStopped, StoppedBy: JobByAgent, News: JobNewsNone, At: at.Add(11 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	byName, _ = s.SandboxJob(ctx, sb.ID, "test")
	if byName.ID != "j4" {
		t.Fatalf("newest by name = %+v", byName)
	}
	byID, _ := s.SandboxJob(ctx, sb.ID, "j2")
	if byID.ID != "j2" {
		t.Fatalf("by ID = %+v", byID)
	}
	if _, err := s.SandboxJob(ctx, other.ID, "test"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another computer's job: %v", err)
	}

	// News goes once; an end that tells nobody has none to send.
	unsent, _ := s.UnsentJobNews(ctx)
	if len(unsent) != 1 || unsent[0].ID != "j2" {
		t.Fatalf("unsent = %+v", unsent)
	}
	if ok, _ := s.ClaimJobNews(ctx, "j2", JobNewsChat); !ok {
		t.Fatal("news not claimed")
	}
	if ok, _ := s.ClaimJobNews(ctx, "j2", JobNewsHome); ok {
		t.Fatal("news claimed twice")
	}
	if ok, _ := s.ClaimJobNews(ctx, "j1", JobNewsChat); ok {
		t.Fatal("a running job's news claimed")
	}
	if unsent, _ := s.UnsentJobNews(ctx); len(unsent) != 0 {
		t.Fatalf("unsent after = %+v", unsent)
	}

	// Pruning leaves running jobs.
	if err := s.PruneJobs(ctx, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	list, _ = s.Jobs(ctx, work.ID, JobFilter{}, 10)
	if len(list) != 2 {
		t.Fatalf("after pruning = %+v", list)
	}
	// A kept job that ended with its computer waits: it's listed and not pruned until it's let go.
	kept := Job{ID: "kept", EnvironmentID: work.ID, SandboxID: sb.ID, Name: "kept", Command: []string{"x"}, Restart: RestartOnFailure, StartedAt: at}
	if err := s.CreateJob(ctx, kept); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.DropJobWait(ctx, "kept"); ok {
		t.Fatal("a running job let go")
	}
	if _, err := s.EndJob(ctx, "kept", JobEnd{State: JobEnded, EndReason: JobEndComputer, News: JobNewsNone, At: at, Waits: JobWaitsComputer}); err != nil {
		t.Fatal(err)
	}
	if err := s.PruneJobs(ctx, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	waiting, err := s.WaitingJobs(ctx, sb.ID)
	if err != nil || len(waiting) != 1 || !waiting[0].Waiting() {
		t.Fatalf("waiting = %+v, %v", waiting, err)
	}
	if list, _ = s.Jobs(ctx, work.ID, JobFilter{Since: at.Add(time.Hour)}, 10); len(list) != 3 {
		t.Fatalf("listed = %+v", list)
	}
	if ok, _ := s.DropJobWait(ctx, "kept"); !ok {
		t.Fatal("not let go")
	}
	if err := s.PruneJobs(ctx, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if list, _ = s.Jobs(ctx, work.ID, JobFilter{}, 10); len(list) != 2 {
		t.Fatalf("after letting it go = %+v", list)
	}
	if err := s.DeleteJob(ctx, "j1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Job(ctx, work.ID, "j1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted job: %v", err)
	}
}
