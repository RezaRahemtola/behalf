package a2a

import (
	"strings"
	"testing"

	"gno.land/p/nt/uassert/v0"
)

var allStates = []State{
	StateSubmitted, StateWorking, StateCompleted, StateFailed,
	StateCanceled, StateInputRequired, StateRejected, StateAuthRequired,
}

var legal = map[State][]State{
	StateSubmitted:     {StateWorking, StateInputRequired, StateAuthRequired, StateRejected, StateCanceled, StateFailed, StateCompleted},
	StateWorking:       {StateInputRequired, StateAuthRequired, StateCompleted, StateFailed, StateCanceled},
	StateInputRequired: {StateWorking, StateCompleted, StateFailed, StateCanceled, StateRejected},
	StateAuthRequired:  {StateWorking, StateFailed, StateCanceled, StateRejected},
}

func isLegal(from, to State) bool {
	for _, t := range legal[from] {
		if t == to {
			return true
		}
	}
	return false
}

func TestStateStrings(t *testing.T) {
	uassert.Equal(t, "TASK_STATE_SUBMITTED", string(StateSubmitted))
	uassert.Equal(t, "TASK_STATE_WORKING", string(StateWorking))
	uassert.Equal(t, "TASK_STATE_COMPLETED", string(StateCompleted))
	uassert.Equal(t, "TASK_STATE_FAILED", string(StateFailed))
	uassert.Equal(t, "TASK_STATE_CANCELED", string(StateCanceled))
	uassert.Equal(t, "TASK_STATE_INPUT_REQUIRED", string(StateInputRequired))
	uassert.Equal(t, "TASK_STATE_REJECTED", string(StateRejected))
	uassert.Equal(t, "TASK_STATE_AUTH_REQUIRED", string(StateAuthRequired))
}

func TestTransitionTable(t *testing.T) {
	for _, from := range allStates {
		for _, to := range allStates {
			want := isLegal(from, to)
			uassert.Equal(t, want, CanTransition(from, to), string(from)+" -> "+string(to))
			err := Transition(from, to)
			if want {
				uassert.NoError(t, err, string(from)+" -> "+string(to))
			} else {
				uassert.Error(t, err, string(from)+" -> "+string(to))
			}
		}
	}
}

func TestTerminal(t *testing.T) {
	for _, s := range allStates {
		want := s == StateCompleted || s == StateFailed || s == StateCanceled || s == StateRejected
		uassert.Equal(t, want, s.Terminal(), string(s))
		if want {
			for _, to := range allStates {
				uassert.False(t, CanTransition(s, to), string(s)+" -> "+string(to))
				uassert.Error(t, Transition(s, to))
			}
		}
	}
}

func TestUnknownStates(t *testing.T) {
	var unspecified State = "TASK_STATE_UNSPECIFIED"
	uassert.False(t, unspecified.Terminal())
	for _, s := range allStates {
		uassert.False(t, CanTransition(unspecified, s))
		uassert.False(t, CanTransition(s, unspecified))
	}
}

func TestTransitionErrorMessage(t *testing.T) {
	err := Transition(StateCompleted, StateWorking)
	if err == nil {
		t.Fatal("expected error")
	}
	uassert.Equal(t, "invalid transition TASK_STATE_COMPLETED -> TASK_STATE_WORKING", err.Error())
	uassert.True(t, strings.Contains(Transition(StateWorking, StateWorking).Error(), "TASK_STATE_WORKING -> TASK_STATE_WORKING"))
}
