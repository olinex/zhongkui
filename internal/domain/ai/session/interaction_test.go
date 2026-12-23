package session

import (
	"testing"
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// runningFacts 构造「存在在途活动」的事实快照，仅用于推导用例。
func runningFacts(substate models.AgentInteractionSubstate) InteractionFacts {
	facts := NewInteractionFacts(0)
	facts.LiveRunning = true
	facts.LiveSubstate = substate
	return facts
}

// waitingFacts 构造「存在挂起现场」的事实快照。
func waitingFacts(kind models.AgentInteractionSubstate) InteractionFacts {
	facts := NewInteractionFacts(0)
	facts.PendingKind = kind
	return facts
}

// pausedFacts 构造「无在途活动、无挂起现场、未锁定」的事实快照，终局阶段决定暂停子状态。
func pausedFacts(phase models.AgentRunPhase) InteractionFacts {
	facts := NewInteractionFacts(0)
	facts.LastAssistantPhase = phase
	return facts
}

// lockedFacts 构造「有效轮次已达上限」的事实快照。
func lockedFacts() InteractionFacts {
	facts := NewInteractionFacts(3)
	facts.UserTurns = 3
	return facts
}

// derivedStateCase 是「事实 → 推导结果」的代表性用例，供推导断言与守卫矩阵两组测试共用，
// 保证守卫判定与推导结果始终对齐同源。
type derivedStateCase struct {
	name     string
	facts    InteractionFacts
	state    models.AgentInteractionState
	substate models.AgentInteractionSubstate
	locked   bool
}

// representativeStates 覆盖四个主状态（含全部子状态）共 11 组代表事实。
func representativeStates() []derivedStateCase {
	return []derivedStateCase{
		{"running/generating", runningFacts(models.AgentInteractionSubstateGenerating), models.AgentInteractionStateRunning, models.AgentInteractionSubstateGenerating, false},
		{"running/thinking", runningFacts(models.AgentInteractionSubstateThinking), models.AgentInteractionStateRunning, models.AgentInteractionSubstateThinking, false},
		{"running/tool_calling", runningFacts(models.AgentInteractionSubstateToolCalling), models.AgentInteractionStateRunning, models.AgentInteractionSubstateToolCalling, false},
		{"running/compacting", runningFacts(models.AgentInteractionSubstateCompacting), models.AgentInteractionStateRunning, models.AgentInteractionSubstateCompacting, false},
		{"waiting/approval", waitingFacts(models.AgentInteractionSubstateApproval), models.AgentInteractionStateWaiting, models.AgentInteractionSubstateApproval, false},
		{"waiting/answer", waitingFacts(models.AgentInteractionSubstateAnswer), models.AgentInteractionStateWaiting, models.AgentInteractionSubstateAnswer, false},
		{"paused/idle", pausedFacts(models.AgentRunPhaseNone), models.AgentInteractionStatePaused, models.AgentInteractionSubstateIdle, false},
		{"paused/success", pausedFacts(models.AgentRunPhaseDone), models.AgentInteractionStatePaused, models.AgentInteractionSubstateSuccess, false},
		{"paused/failed", pausedFacts(models.AgentRunPhaseFailed), models.AgentInteractionStatePaused, models.AgentInteractionSubstateFailed, false},
		{"paused/aborted", pausedFacts(models.AgentRunPhaseCancelled), models.AgentInteractionStatePaused, models.AgentInteractionSubstateAborted, false},
		{"locked", lockedFacts(), models.AgentInteractionStateLocked, models.AgentInteractionSubstateNone, true},
	}
}

// assertSnapshotEqual 断言推导出参与期望完全一致（含 locked 与空子状态口径）。
func assertSnapshotEqual(t *testing.T, got InteractionSnapshot, want derivedStateCase) {
	t.Helper()
	if got.State != want.state || got.Substate != want.substate || got.Locked != want.locked {
		t.Errorf("StateOf(%s) = (%q, %q, locked=%v), want (%q, %q, locked=%v)",
			want.name, got.State, got.Substate, got.Locked, want.state, want.substate, want.locked)
	}
}

// TestStateOf_Representative 表驱动断言每个代表性事实落点正确（四主状态与全部子状态各一例），
// 轮次字段透传不失真。
func TestStateOf_Representative(t *testing.T) {
	for _, tc := range representativeStates() {
		t.Run(tc.name, func(t *testing.T) {
			got := StateOf(tc.facts)
			assertSnapshotEqual(t, got, tc)
			if got.UserTurns != tc.facts.UserTurns || got.MaxUserTurns != tc.facts.MaxUserTurns {
				t.Errorf("StateOf(%s) turns = (%d, %d), want (%d, %d)",
					tc.name, got.UserTurns, got.MaxUserTurns, tc.facts.UserTurns, tc.facts.MaxUserTurns)
			}
		})
	}
}

// TestStateOf_EmptySession 断言无任何消息的空会话落为 暂停/未开始，与「上次成功」可区分。
func TestStateOf_EmptySession(t *testing.T) {
	got := StateOf(NewInteractionFacts(0))
	if got.State != models.AgentInteractionStatePaused || got.Substate != models.AgentInteractionSubstateIdle {
		t.Errorf("StateOf(empty) = (%q, %q), want (paused, idle)", got.State, got.Substate)
	}
	if got.Locked {
		t.Error("StateOf(empty).Locked = true, want false")
	}
}

// TestStateOf_EmptyPhasePanics 断言空串终局阶段直接 panic：枚举事实须以 NewInteractionFacts 的 none
// 起底，零值不得靠兜底掩盖（见项目规范「枚举取值非空」）。
func TestStateOf_EmptyPhasePanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("StateOf(paused, empty phase) did not panic, want panic")
		}
	}()
	StateOf(InteractionFacts{LastAssistantPhase: ""})
}

func TestStateOf_Priority(t *testing.T) {
	// 轮次已满但存在在途活动：仍为运行中，活动优先于锁定。
	running := StateOf(InteractionFacts{
		LiveRunning: true, LiveSubstate: models.AgentInteractionSubstateThinking,
		PendingKind: models.AgentInteractionSubstateApproval, UserTurns: 9, MaxUserTurns: 9,
	})
	if running.State != models.AgentInteractionStateRunning || running.Substate != models.AgentInteractionSubstateThinking {
		t.Errorf("StateOf(running over locked) = (%q, %q), want (running, thinking)", running.State, running.Substate)
	}
	// 轮次已满但存在挂起现场：仍为等待中，挂起现场优先于锁定。
	waiting := StateOf(InteractionFacts{
		PendingKind: models.AgentInteractionSubstateAnswer, UserTurns: 9, MaxUserTurns: 9,
	})
	if waiting.State != models.AgentInteractionStateWaiting || waiting.Substate != models.AgentInteractionSubstateAnswer {
		t.Errorf("StateOf(waiting over locked) = (%q, %q), want (waiting, answer)", waiting.State, waiting.Substate)
	}
}

// TestStateOf_Normalization 断言归一化兜底：运行子状态为空 / 非法 → generating；挂起种类非法 →
// approval；MaxUserTurns <= 0 时轮次再大也永不锁定。
func TestStateOf_Normalization(t *testing.T) {
	if got := StateOf(runningFacts("")); got.Substate != models.AgentInteractionSubstateGenerating {
		t.Errorf("StateOf(running, empty substate).Substate = %q, want generating", got.Substate)
	}
	if got := StateOf(runningFacts("bogus")); got.Substate != models.AgentInteractionSubstateGenerating {
		t.Errorf("StateOf(running, invalid substate).Substate = %q, want generating", got.Substate)
	}
	if got := StateOf(waitingFacts("bogus")); got.Substate != models.AgentInteractionSubstateApproval {
		t.Errorf("StateOf(waiting, invalid kind).Substate = %q, want approval", got.Substate)
	}
	// 暂停子状态：无终局事实（none）落为未开始；未知终局阶段仍兜底为成功。
	if got := StateOf(pausedFacts(models.AgentRunPhaseNone)); got.Substate != models.AgentInteractionSubstateIdle {
		t.Errorf("StateOf(paused, none phase).Substate = %q, want idle", got.Substate)
	}
	if got := StateOf(pausedFacts("bogus")); got.Substate != models.AgentInteractionSubstateSuccess {
		t.Errorf("StateOf(paused, unknown phase).Substate = %q, want success", got.Substate)
	}
	for _, max := range []int{0, -1, -100} {
		got := StateOf(InteractionFacts{UserTurns: 1000, MaxUserTurns: max, LastAssistantPhase: models.AgentRunPhaseNone})
		if got.State != models.AgentInteractionStatePaused || got.Locked {
			t.Errorf("StateOf(turns=1000, max=%d) = (%q, locked=%v), want (paused, false)", max, got.State, got.Locked)
		}
	}
}

// TestStateOf_Total 遍历字段笛卡尔积（含各字段零值组合；终局阶段一律取已登记成员，空串由
// TestStateOf_EmptyPhasePanics 单独守护）断言全函数性：State 恒为四个主状态之一，且 Locked 与
// State==locked 严格一致，不存在空档或并列。
func TestStateOf_Total(t *testing.T) {
	validStates := make(map[models.AgentInteractionState]bool)
	for _, state := range models.AllAgentInteractionStates() {
		validStates[state] = true
	}
	running := []bool{false, true}
	liveSubstates := []models.AgentInteractionSubstate{models.AgentInteractionSubstateNone, models.AgentInteractionSubstateGenerating, models.AgentInteractionSubstateThinking, models.AgentInteractionSubstateApproval, "bogus"}
	pendingKinds := []models.AgentInteractionSubstate{models.AgentInteractionSubstateNone, models.AgentInteractionSubstateAnswer, models.AgentInteractionSubstateApproval, "bogus"}
	turns := [][2]int{{0, 0}, {0, 20}, {5, 0}, {5, 5}, {6, 5}, {20, 20}}
	phases := []models.AgentRunPhase{models.AgentRunPhaseNone, models.AgentRunPhaseDone, models.AgentRunPhaseFailed, models.AgentRunPhaseCancelled, models.AgentRunPhaseRunning, models.AgentRunPhaseSuspended, "bogus"}
	count := 0
	for _, runningFlag := range running {
		for _, live := range liveSubstates {
			for _, pending := range pendingKinds {
				for _, turn := range turns {
					for _, phase := range phases {
						facts := InteractionFacts{
							LiveRunning: runningFlag, LiveSubstate: live, PendingKind: pending,
							UserTurns: turn[0], MaxUserTurns: turn[1], LastAssistantPhase: phase,
						}
						got := StateOf(facts)
						count++
						if !validStates[got.State] {
							t.Fatalf("StateOf(%+v).State = %q, want one of the four main states", facts, got.State)
						}
						if got.Locked != (got.State == models.AgentInteractionStateLocked) {
							t.Fatalf("StateOf(%+v).Locked = %v, want it derived from State (%q)", facts, got.Locked, got.State)
						}
						if got.State == models.AgentInteractionStateLocked && got.Substate != models.AgentInteractionSubstateNone {
							t.Fatalf("StateOf(%+v) = locked with substate %q, want the none substate", facts, got.Substate)
						}
					}
				}
			}
		}
	}
	if count != len(running)*len(liveSubstates)*len(pendingKinds)*len(turns)*len(phases) {
		t.Fatalf("covered cases = %d, want the full cartesian product", count)
	}
}

// assertGuard 断言守卫返回值与期望一致：允许时为 nil，拒绝时 errors.Is 命中对应哨兵。
func assertGuard(t *testing.T, guard string, got, want error, label string) {
	t.Helper()
	switch {
	case want == nil && got != nil:
		t.Errorf("%s(%s) = %v, want nil", guard, label, got)
	case want != nil && !errors.Is(got, want):
		t.Errorf("%s(%s) = %v, want %v", guard, label, got, want)
	}
}

// TestCanSend_DerivedStates 断言发送守卫矩阵：仅暂停允许；已锁定返回 contract.ErrInteractionLocked；
// 运行中 / 等待中返回 contract.ErrInteractionBusy。
func TestCanSend_DerivedStates(t *testing.T) {
	for _, tc := range representativeStates() {
		var want error
		switch tc.state {
		case models.AgentInteractionStatePaused:
			want = nil
		case models.AgentInteractionStateLocked:
			want = contract.ErrInteractionLocked
		default:
			want = contract.ErrInteractionBusy
		}
		assertGuard(t, "CanSend", CanSend(tc.facts), want, tc.name)
	}
}

// TestCanCancel_DerivedStates 断言中止守卫矩阵：仅运行中 / 等待中允许，其余 contract.ErrInteractionBusy。
func TestCanCancel_DerivedStates(t *testing.T) {
	for _, tc := range representativeStates() {
		var want error = contract.ErrInteractionBusy
		if tc.state == models.AgentInteractionStateRunning || tc.state == models.AgentInteractionStateWaiting {
			want = nil
		}
		assertGuard(t, "CanCancel", CanCancel(tc.facts), want, tc.name)
	}
}

// TestCanRollback_DerivedStates 断言回滚守卫矩阵：仅运行中拒绝，暂停 / 已锁定 / 等待中放行。
func TestCanRollback_DerivedStates(t *testing.T) {
	for _, tc := range representativeStates() {
		var want error = contract.ErrInteractionBusy
		if tc.state == models.AgentInteractionStatePaused || tc.state == models.AgentInteractionStateLocked ||
			tc.state == models.AgentInteractionStateWaiting {
			want = nil
		}
		assertGuard(t, "CanRollback", CanRollback(tc.facts), want, tc.name)
	}
}

// TestCanCompact_DerivedStates 断言压缩守卫矩阵：仅暂停 / 已锁定允许；压缩是一次在途活动，等待中也不允许。
func TestCanCompact_DerivedStates(t *testing.T) {
	for _, tc := range representativeStates() {
		var want error = contract.ErrInteractionBusy
		if tc.state == models.AgentInteractionStatePaused || tc.state == models.AgentInteractionStateLocked {
			want = nil
		}
		assertGuard(t, "CanCompact", CanCompact(tc.facts), want, tc.name)
	}
}

// TestCanRerunUserInput_DerivedStates 断言回退待输入回合守卫矩阵：仅运行中拒绝，暂停 / 已锁定 / 等待中放行。
func TestCanRerunUserInput_DerivedStates(t *testing.T) {
	for _, tc := range representativeStates() {
		var want error = contract.ErrInteractionBusy
		if tc.state == models.AgentInteractionStatePaused || tc.state == models.AgentInteractionStateLocked ||
			tc.state == models.AgentInteractionStateWaiting {
			want = nil
		}
		assertGuard(t, "CanRerunUserInput", CanRerunUserInput(tc.facts), want, tc.name)
	}
}
