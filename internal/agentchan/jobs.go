package agentchan

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// StartJob starts a job in the guest of sandbox id (docs/agent-cli.md#jobs): its state once it
// runs, or once it ended at once. Its times are the guest's.
func (h *Hub) StartJob(ctx context.Context, id string, req agentproto.JobStart) (agentproto.JobState, error) {
	var out agentproto.JobState
	err := h.requestLimit(ctx, id, agentproto.Header{Kind: agentproto.KindJobStart}, req, &out, 64<<10)
	return out, err
}

// StopJob stops a job in the guest of sandbox id, and returns how it ended. Its times are the
// guest's.
func (h *Hub) StopJob(ctx context.Context, id, job string) (agentproto.JobState, error) {
	var out agentproto.JobState
	err := h.requestLimit(ctx, id, agentproto.Header{Kind: agentproto.KindJobStop}, agentproto.JobRef{ID: job}, &out, 64<<10)
	return out, err
}

// JobLog reads a job's output in the guest of sandbox id.
func (h *Hub) JobLog(ctx context.Context, id string, req agentproto.JobLogRequest) (agentproto.JobLog, error) {
	var out agentproto.JobLog
	err := h.requestLimit(ctx, id, agentproto.Header{Kind: agentproto.KindJobLog}, req, &out, 2*agentproto.MaxJobLog+(4<<10))
	return out, err
}

// TaskLog reads the output of a background task of a chat's harness in the guest of sandbox id.
func (h *Hub) TaskLog(ctx context.Context, id string, req agentproto.TaskLogRequest) (agentproto.TaskLog, error) {
	var out agentproto.TaskLog
	err := h.requestLimit(ctx, id, agentproto.Header{Kind: agentproto.KindTaskLog}, req, &out, 2*agentproto.MaxJobLog+(4<<10))
	return out, err
}

// WatchJobs calls each with the jobs the guest of sandbox id knows, at once and then on each
// change, until ctx ends or the guest goes away. Times are in the host's clock.
func (h *Hub) WatchJobs(ctx context.Context, id string, each func(agentproto.JobStates)) error {
	st, err := h.open(ctx, id, agentproto.Header{Kind: agentproto.KindJobWatch})
	if err != nil {
		return err
	}
	defer st.Close()
	stop := context.AfterFunc(ctx, func() { st.Close() })
	defer stop()
	if err := agentproto.WriteJSONLine(st, struct{}{}); err != nil {
		return err
	}
	br := bufio.NewReader(st)
	for {
		var line json.RawMessage
		if err := agentproto.ReadJSONLineLimit(br, &line, 1<<20); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		var e agentproto.Error
		if json.Unmarshal(line, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		var out agentproto.JobStates
		if err := json.Unmarshal(line, &out); err != nil {
			return err
		}
		now := time.Now().Unix()
		for i, j := range out.Jobs {
			out.Jobs[i] = jobInHostClock(j, out.Clock, now)
		}
		out.Clock = now
		each(out)
	}
}

// jobInHostClock moves a job's times from the guest's clock, which read clock, to the host's,
// which reads now.
func jobInHostClock(j agentproto.JobState, clock, now int64) agentproto.JobState {
	if clock == 0 {
		return j
	}
	shift := now - clock
	if j.Started != 0 {
		j.Started += shift
	}
	if j.Ended != 0 {
		j.Ended += shift
	}
	return j
}
