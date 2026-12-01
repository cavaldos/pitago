package app

import (
	"encoding/json"
	"testing"
	"time"

	"pitago/src/pirpc"
)

// agent_end is a per-round boundary (pi emits agent_start…agent_end per
// round, agent_settled once when fully idle): it must NOT clear the running
// state, otherwise the footer flickers to ready/Idle between thinking and
// tool rounds of the same turn.
func TestAgentEndKeepsRunning(t *testing.T) {
	m := New(nil, t.TempDir())
	m.thinking = true
	m.Status = "pi is running…"
	m.pet.status = petWorking
	m.pet.inTurn = true
	um, _ := m.Update(piEventMsg{Event: pirpc.Event{Type: "agent_end", Raw: json.RawMessage(`{}`)}})
	m2 := um.(Model)
	if !m2.thinking || m2.Status != "pi is running…" {
		t.Fatalf("agent_end must keep running, thinking=%v status=%q", m2.thinking, m2.Status)
	}
	if m2.pet.status != petWorking || !m2.pet.inTurn {
		t.Fatalf("agent_end must keep pet working: %+v", m2.pet)
	}
	// …while the terminal settled event still clears everything.
	um, _ = m2.Update(piEventMsg{Event: pirpc.Event{Type: "agent_settled", Raw: json.RawMessage(`{}`)}})
	m3 := um.(Model)
	if m3.thinking || m3.Status != "ready" {
		t.Fatalf("settled should reset, thinking=%v status=%q", m3.thinking, m3.Status)
	}
}

func TestAgentEndRecoversWhenSettleEventIsMissing(t *testing.T) {
	pi, _ := spawnFakePi(t, nil)
	m := New(pi, t.TempDir())
	m = feed(t, m, piEventMsg{pirpc.Event{Type: "agent_start"}})
	m.pet.status = petWriting
	m.Todos = []TodoItem{{ID: "todo", Status: TodoInProgress}}
	m.task.activeID = "todo"
	m.blocks = []Block{{Kind: "tool", ToolName: "bash", ToolStatus: "running"}}
	m.Dialogs = []*Dialog{{Kind: "test"}}

	updated, timer := m.Update(piEventMsg{pirpc.Event{Type: "agent_end"}})
	m = updated.(Model)
	if timer == nil || !m.thinking {
		t.Fatal("agent_end must leave the turn busy and schedule a state check")
	}
	tick := runProbeCmd(timer, 3*time.Second)
	updated, probe := m.Update(tick)
	if probe == nil {
		t.Fatal("the state check must run even with a dialog open")
	}
	m = updated.(Model)
	result := probe().(stateRefreshMsg)
	if result.err != nil {
		t.Fatal(result.err)
	}
	busy := result
	busy.state.IsStreaming = true
	updated, retry := m.Update(busy)
	if !updated.(Model).thinking || retry == nil {
		t.Fatal("a streaming round must stay busy and be checked again")
	}
	newer := feed(t, m, piEventMsg{pirpc.Event{Type: "agent_start"}})
	if next := feed(t, newer, result); !next.thinking {
		t.Fatal("a stale idle reply must not end a newer run")
	}
	m = feed(t, m, result)
	if m.turnBusy() || m.Status != "ready" || m.pet.inTurn {
		t.Fatal("idle Pi must clear writing and stale tool status without agent_settled")
	}
	if m.Todos[0].Status != TodoInProgress {
		t.Fatal("settling the agent must not change task progress")
	}
	if _, cmd := m.Update(tick); cmd != nil {
		t.Fatal("once settled, an outstanding timer must not poll Pi")
	}
}
