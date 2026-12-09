package agentcall

import (
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// jobCaller answers the job methods with the job j, as the methods' handlers in Studio would.
type jobCaller struct {
	starts []map[string]any
	job    agentproto.JobInfo
	logs   []agentproto.JobLogs // job_logs answers, in turn; the last again after them
	asked  []map[string]any
}

func (j *jobCaller) caller() *fakeCaller {
	n := 0
	return &fakeCaller{reply: func(method string, raw json.RawMessage) (any, error) {
		var p map[string]any
		_ = json.Unmarshal(raw, &p)
		switch method {
		case agentproto.MethodJobStart:
			j.starts = append(j.starts, p)
			return j.job, nil
		case agentproto.MethodJobList:
			return map[string]any{"jobs": []agentproto.JobInfo{j.job}}, nil
		case agentproto.MethodJobLogs:
			j.asked = append(j.asked, p)
			if len(j.logs) == 0 {
				return agentproto.JobLogs{}, nil
			}
			l := j.logs[min(n, len(j.logs)-1)]
			n++
			return l, nil
		case agentproto.MethodJobStop, agentproto.MethodJobRestart:
			if p["name"] != j.job.Name {
				return nil, errors.New("this computer has no job " + strconv.Quote(p["name"].(string)))
			}
			return j.job, nil
		}
		return nil, errors.New("unexpected " + method)
	}}
}

func code(n int) *int { return &n }

func TestJobStart(t *testing.T) {
	j := &jobCaller{job: agentproto.JobInfo{ID: "j1", Name: "npm", Command: []string{"npm", "run", "dev"}, State: "running", Log: "/var/log/studio/jobs/npm.log"}}
	r := runCLI(t, j.caller(), "", nil, "job", "start", "--quiet", "--name=web", "--dir", "app", "--", "npm", "run", "dev")
	if r.code != ExitOK || !strings.Contains(r.stdout, "npm runs: npm run dev") {
		t.Fatalf("code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	got := j.starts[0]
	if got["name"] != "web" || got["quiet"] != true || got["dir"] != "/workspace/web/app" || len(got["command"].([]any)) != 3 {
		t.Fatalf("start %v", got)
	}
	// Without --: the command starts at its first word; the directory is here.
	r = runCLI(t, j.caller(), "", nil, "job", "start", "pnpm dev --port 5173")
	if r.code != ExitOK || j.starts[1]["dir"] != "/workspace/web" || j.starts[1]["command"].([]any)[0] != "pnpm dev --port 5173" || j.starts[1]["name"] != nil {
		t.Fatalf("start %v (%s)", j.starts[1], r.stderr)
	}
	for _, args := range [][]string{
		{"job", "start"},
		{"job", "start", "--port", "http", "--", "x"},
		{"job", "start", "--every", "1", "--", "x"},
		{"job", "start", "--name"},
	} {
		if r := runCLI(t, j.caller(), "", nil, args...); r.code != ExitUsage {
			t.Errorf("%q exits %d", args, r.code)
		}
	}
}

func TestJobStartExitsAtOnce(t *testing.T) {
	j := &jobCaller{job: agentproto.JobInfo{ID: "j1", Name: "dev", Command: []string{"nope"}, State: "exited", Code: code(127)},
		logs: []agentproto.JobLogs{{JobLog: agentproto.JobLog{Output: "bash: line 1: nope: command not found\n"}}}}
	r := runCLI(t, j.caller(), "", nil, "job", "start", "--", "nope")
	if r.code != ExitFailed || !strings.Contains(r.stderr, "dev exited with code 127 at once") || !strings.Contains(r.stderr, "  bash: line 1: nope: command not found") {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
}

func TestJobStartWaitsForItsPort(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	j := &jobCaller{job: agentproto.JobInfo{ID: "j1", Name: "dev", Command: []string{"npm run dev"}, State: "running", Port: port}}
	r := runCLI(t, j.caller(), "", nil, "job", "start", "--port", strconv.Itoa(port), "npm run dev")
	if r.code != ExitOK || !strings.Contains(r.stdout, "answers on port") || j.starts[0]["port"] != float64(port) {
		t.Fatalf("code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	// A port nothing answers on: the job exited meanwhile.
	l.Close()
	j.job.State, j.job.Code = "exited", code(1)
	running := j.job
	running.State = "running"
	f := j.caller()
	starts := 0
	inner := f.reply
	f.reply = func(method string, raw json.RawMessage) (any, error) {
		if method == agentproto.MethodJobStart {
			starts++
			return running, nil
		}
		return inner(method, raw)
	}
	j.logs = []agentproto.JobLogs{{JobLog: agentproto.JobLog{Output: "Error: port in use\n"}}}
	r = runCLI(t, f, "", nil, "job", "start", "--port", strconv.Itoa(port), "npm run dev")
	if r.code != ExitFailed || !strings.Contains(r.stderr, "dev exited with code 1 before it answered") || !strings.Contains(r.stderr, "port in use") {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
}

func TestJobListAndStop(t *testing.T) {
	started := time.Now().Add(-time.Hour).Unix()
	j := &jobCaller{job: agentproto.JobInfo{ID: "j1", Name: "dev", Command: []string{"npm", "run", "dev"}, State: "running", Port: 3000, Started: started}}
	r := runCLI(t, j.caller(), "", nil, "job", "list")
	if r.code != ExitOK || !strings.Contains(r.stdout, "NAME") || !strings.Contains(r.stdout, "dev   running") || !strings.Contains(r.stdout, "3000") {
		t.Fatalf("code %d, stdout %q", r.code, r.stdout)
	}
	j.job.State, j.job.StoppedBy = "stopped", "agent"
	r = runCLI(t, j.caller(), "", nil, "job", "stop", "dev")
	if r.code != ExitOK || r.stdout != "dev was stopped.\n" {
		t.Fatalf("code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	if r := runCLI(t, j.caller(), "", nil, "job", "stop", "web"); r.code != ExitFailed || !strings.Contains(r.stderr, `no job "web"`) {
		t.Fatalf("an unknown job: %d %q", r.code, r.stderr)
	}
	if r := runCLI(t, j.caller(), "", nil, "job", "stop"); r.code != ExitUsage {
		t.Fatalf("no name: %d", r.code)
	}
	// The restarted job's port answers, on a port of the test's own: a fixed one may be taken,
	// or free, on the machine running it.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	j.job.State, j.job.Port = "running", ln.Addr().(*net.TCPAddr).Port
	if r := runCLI(t, j.caller(), "", nil, "job", "restart", "dev"); r.code != ExitOK || !strings.Contains(r.stdout, "dev runs") || !strings.Contains(r.stdout, "It answers on port") {
		t.Fatalf("restart: %d %q %q", r.code, r.stdout, r.stderr)
	}
}

func TestJobLogsFollow(t *testing.T) {
	old := jobFollow
	jobFollow = time.Millisecond
	defer func() { jobFollow = old }()
	running := agentproto.JobInfo{ID: "j1", Name: "dev", State: "running"}
	ended := agentproto.JobInfo{ID: "j1", Name: "dev", State: "exited", Code: code(0)}
	j := &jobCaller{job: running, logs: []agentproto.JobLogs{
		{JobLog: agentproto.JobLog{Output: "a\nb\n", From: 0, To: 4, Running: true}, Job: running},
		{JobLog: agentproto.JobLog{Output: "", From: 4, To: 4, Running: true}, Job: running},
		{JobLog: agentproto.JobLog{Output: "c\n", From: 4, To: 6}, Job: ended},
	}}
	r := runCLI(t, j.caller(), "", nil, "job", "logs", "dev", "-f")
	if r.code != ExitOK || r.stdout != "a\nb\nc\n" || !strings.Contains(r.stderr, "dev exited with code 0") {
		t.Fatalf("code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	if j.asked[0]["from"] != -1.0 || j.asked[1]["from"] != 4.0 || j.asked[2]["from"] != 4.0 {
		t.Fatalf("asked %v", j.asked)
	}
	// Without -f, one answer.
	j.asked = nil
	r = runCLI(t, j.caller(), "", nil, "job", "logs", "--all", "dev")
	if r.code != ExitOK || len(j.asked) != 1 || j.asked[0]["from"] != 0.0 {
		t.Fatalf("code %d, asked %v", r.code, j.asked)
	}
}

func TestJobHelp(t *testing.T) {
	r := runCLI(t, &fakeCaller{}, "", nil, "job", "--help")
	if r.code != ExitOK || !strings.Contains(r.stdout, "studio job start") {
		t.Fatalf("help: %d %q", r.code, r.stdout)
	}
	r = runCLI(t, &fakeCaller{}, "", nil, "--help")
	if !strings.Contains(r.stdout, "job logs <name> [-f]") {
		t.Fatalf("the command's help leaves jobs out: %q", r.stdout)
	}
	if r := runCLI(t, &fakeCaller{}, "", nil, "job", "start", "--help"); r.code != ExitOK {
		t.Fatalf("start --help: %d", r.code)
	}
	if r := runCLI(t, &fakeCaller{}, "", nil, "job", "begin"); r.code != ExitUsage {
		t.Fatalf("unknown: %d", r.code)
	}
}

func TestJobCommandLine(t *testing.T) {
	for _, c := range []struct {
		in   []string
		want string
	}{
		{[]string{"npm run dev && echo ok"}, "npm run dev && echo ok"},
		{[]string{"npm", "run", "dev"}, "npm run dev"},
		{[]string{"sh", "-c", "echo 'hi'"}, `sh -c 'echo '\''hi'\'''`},
		{[]string{"printf", ""}, "printf ''"},
	} {
		if got := agentproto.JobCommandLine(c.in); got != c.want {
			t.Errorf("JobCommandLine(%q) = %s, want %s", c.in, got, c.want)
		}
	}
}
