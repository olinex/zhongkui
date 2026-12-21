package ai

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"zhongkuisec.com/zhongkui/internal/domain/ai/turns"
)

func newAssistantTestContext(t *testing.T) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/ai/agent/1/events?after=0", nil)
	return c, rec
}

func parseAssistantLines(t *testing.T, body string) []turns.Event {
	t.Helper()
	blocks := strings.Split(strings.TrimSpace(body), "\n\n")
	out := make([]turns.Event, 0, len(blocks))
	for _, block := range blocks {
		block = strings.TrimSpace(block)
		if block == "" || strings.HasPrefix(block, ":") {
			continue
		}
		lines := strings.Split(block, "\n")
		payload := ""
		for _, line := range lines {
			if strings.HasPrefix(line, "data: ") {
				payload = strings.TrimPrefix(line, "data: ")
			}
		}
		if payload == "" {
			continue
		}
		var event turns.Event
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			t.Fatalf("decode event: %v", err)
		}
		out = append(out, event)
	}
	return out
}

func TestStreamAssistantEventsResumeReplay(t *testing.T) {
	c, rec := newAssistantTestContext(t)
	created := turns.Event{
		V:         turns.Version,
		Seq:       3,
		Type:      turns.EventTypeBlockCreated,
		SessionID: 1,
		RunID:     "run-1",
		Payload:   turns.BlockCreatedPayload{BlockSeq: 1, Kind: turns.BlockKindContent},
	}
	stream := &turns.Stream{
		SessionID: 1,
		Replay:    []*turns.Event{&created},
		Resume:    &turns.ResumeInfo{RunID: "run-1", FromSeq: 2},
	}
	streamAssistantEvents(c, stream)

	body := rec.Body.String()
	if !strings.Contains(body, "id: 3") {
		t.Fatalf("缺少事件 id 行: %q", body)
	}
	events := parseAssistantLines(t, body)
	if len(events) != 2 {
		t.Fatalf("事件数 = %d, body = %q", len(events), body)
	}
	if events[0].Type != turns.EventTypeResumeBegin {
		t.Fatalf("首个事件 = %s", events[0].Type)
	}
	begin, ok := events[0].Payload.(map[string]any)
	if !ok || begin["runID"] != "run-1" || begin["fromSeq"] != float64(2) {
		t.Fatalf("resume.begin = %+v", events[0].Payload)
	}
	if events[1].Type != turns.EventTypeBlockCreated || events[1].Seq != 3 {
		t.Fatalf("重放事件 = %+v", events[1])
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("content type = %q", ct)
	}
}

func TestStreamAssistantEventsResumeReset(t *testing.T) {
	c, rec := newAssistantTestContext(t)
	stream := &turns.Stream{
		SessionID: 1,
		Events:    make(chan *turns.Event),
		Resume:    &turns.ResumeInfo{RunID: "run-1", FromSeq: 9, Reset: "gap"},
	}
	streamAssistantEvents(c, stream)

	events := parseAssistantLines(t, rec.Body.String())
	if len(events) != 1 || events[0].Type != turns.EventTypeResumeReset {
		t.Fatalf("事件 = %+v", events)
	}
	payload, ok := events[0].Payload.(map[string]any)
	if !ok || payload["reason"] != "gap" {
		t.Fatalf("resume.reset = %+v", events[0].Payload)
	}
}

func TestStreamAssistantEventsSnapshotOmitsID(t *testing.T) {
	c, rec := newAssistantTestContext(t)
	begin := turns.Event{
		V:         turns.Version,
		Seq:       1,
		Type:      turns.EventTypeSnapshotBegin,
		SessionID: 1,
		Payload:   turns.SnapshotBeginPayload{Mode: "history"},
	}
	message := turns.Event{
		V:         turns.Version,
		Seq:       2,
		Type:      turns.EventTypeSnapshotMessage,
		SessionID: 1,
		Payload:   turns.SnapshotMessagePayload{Message: turns.MessageSnapshot{ID: 7, Role: "user"}},
	}
	live := turns.Event{
		V:         turns.Version,
		Seq:       1,
		Type:      turns.EventTypeBlockCreated,
		SessionID: 1,
		RunID:     "run-live",
		Payload:   turns.BlockCreatedPayload{BlockSeq: 1, Kind: turns.BlockKindContent},
	}
	streamAssistantEvents(c, &turns.Stream{
		SessionID: 1,
		Replay: []*turns.Event{
			&begin,
			&message,
			&live,
		},
	})

	idLines := 0
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		if strings.HasPrefix(line, "id:") {
			idLines++
		}
	}
	if idLines != 1 {
		t.Fatalf("快照事件不应携带 id，实时事件应携带一条；实际 %d，body = %q", idLines, rec.Body.String())
	}
}

func TestStreamAssistantEventsTurnCompleted(t *testing.T) {
	c, rec := newAssistantTestContext(t)
	done := turns.Event{
		V:         turns.Version,
		Seq:       1,
		Type:      turns.EventTypeTurnCompleted,
		SessionID: 1,
		Payload:   turns.TurnCompletedPayload{Phase: "done"},
	}
	streamAssistantEvents(c, &turns.Stream{
		SessionID: 1,
		Replay:    []*turns.Event{&done},
	})
	if !strings.Contains(rec.Body.String(), `"turn.completed"`) {
		t.Fatalf("流缺少 turn.completed: %q", rec.Body.String())
	}
}
