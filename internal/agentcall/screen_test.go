package agentcall

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

type screenCaller struct {
	calls []agentproto.ScreenCall
	on    bool
}

func (c *screenCaller) Call(_ context.Context, method string, params, result any) error {
	if method != agentproto.MethodScreen {
		panic(method)
	}
	call := params.(agentproto.ScreenCall)
	c.calls = append(c.calls, call)
	r := agentproto.ScreenReply{Screen: agentproto.Screen{State: agentproto.ScreenOn}}
	switch call.Action {
	case "start":
		if !c.on {
			r.State = agentproto.ScreenStarting
		}
		c.on = true
	case "screenshot":
		r.Data, r.Type, r.Width, r.Height = []byte("picture"), "image/png", 1440, 900
	case "wait_for_change":
		r.Change = "changed"
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, result)
}

func TestScreenCommand(t *testing.T) {
	shot := agentproto.ScreenCall{Action: "screenshot"}
	settle := agentproto.ScreenCall{Action: "wait_for_change", Seconds: 1.5}
	for _, tt := range []struct {
		args  string
		stdin string
		want  []agentproto.ScreenCall
		out   string
		exit  int
	}{
		{args: "click 10 20", want: []agentproto.ScreenCall{{Action: "left_click", At: []int{10, 20}}}},
		{args: "click --double 10 20 --hold ctrl", want: []agentproto.ScreenCall{{Action: "double_click", At: []int{10, 20}, Text: "ctrl"}}},
		{args: "click 10 20 --shot", want: []agentproto.ScreenCall{{Action: "left_click", At: []int{10, 20}}, settle, shot}, out: "1440 x 900 pixels"},
		{args: "drag 1 2 3 4", want: []agentproto.ScreenCall{{Action: "left_click_drag", From: []int{1, 2}, At: []int{3, 4}}}},
		{args: "type -", stdin: "two\nlines", want: []agentproto.ScreenCall{{Action: "type", Text: "two\nlines"}}},
		{args: "type -- --flag", want: []agentproto.ScreenCall{{Action: "type", Text: "--flag"}}},
		{args: "key ctrl+s", want: []agentproto.ScreenCall{{Action: "key", Text: "ctrl+s"}}},
		{args: "scroll down 5 --at 7,8", want: []agentproto.ScreenCall{{Action: "scroll", Direction: "down", Amount: 5, At: []int{7, 8}}}},
		{args: "wait 2", want: []agentproto.ScreenCall{{Action: "wait_for_change", Seconds: 2}}},
		{args: "screenshot --region 1,2,30,40 -o a.png", want: []agentproto.ScreenCall{{Action: "screenshot", Region: []int{1, 2, 30, 40}}}, out: "a.png\n"},
		{args: "run -- gimp -n a.png", want: []agentproto.ScreenCall{{Action: "start"}, {Action: "status"}, {Action: "run", Args: []string{"gimp", "-n", "a.png"}, Dir: "/work"}}, out: "gimp runs"},
		{args: "click 10", exit: ExitUsage},
		{args: "click 10 -5", exit: ExitUsage},
		{args: "click a b", exit: ExitUsage},
		{args: "scroll", exit: ExitUsage},
		{args: "dance", exit: ExitUsage},
		{args: "key a --nope", exit: ExitUsage},
	} {
		t.Run(tt.args, func(t *testing.T) {
			c := &screenCaller{}
			var out, errs bytes.Buffer
			files := map[string][]byte{}
			env := CLIEnv{Stdin: strings.NewReader(tt.stdin), Stdout: &out, Stderr: &errs, TempDir: "/tmp", Now: time.Now,
				Getwd:     func() (string, error) { return "/work", nil },
				WriteFile: func(name string, b []byte) error { files[name] = b; return nil }}
			exit := RunCLI(context.Background(), c, append([]string{"screen"}, strings.Fields(tt.args)...), env)
			if exit != tt.exit {
				t.Fatalf("exit %d: %s", exit, errs.String())
			}
			if !reflect.DeepEqual(c.calls, tt.want) {
				t.Errorf("calls %+v, not %+v", c.calls, tt.want)
			}
			if !strings.Contains(out.String(), tt.out) {
				t.Errorf("printed %q", out.String())
			}
			for name, b := range files {
				if string(b) != "picture" {
					t.Errorf("%s has %q", name, b)
				}
			}
		})
	}
}
