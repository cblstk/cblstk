package nodeapi

import (
	"errors"
	"testing"
)

func TestTransition(t *testing.T) {
	const invalid = State("")
	// want[state][event]; invalid means the event is refused in that state.
	want := map[State]map[Event]State{
		StateStopped: {
			EventStart: StateStarting, EventReady: invalid, EventStop: invalid,
			EventExitClean: invalid, EventExitError: invalid, EventSleep: StateSleeping,
		},
		StateStarting: {
			EventStart: invalid, EventReady: StateRunning, EventStop: StateStopping,
			EventExitClean: StateStopped, EventExitError: StateCrashed, EventSleep: invalid,
		},
		StateRunning: {
			EventStart: invalid, EventReady: invalid, EventStop: StateStopping,
			EventExitClean: StateStopped, EventExitError: StateCrashed, EventSleep: invalid,
		},
		StateStopping: {
			EventStart: invalid, EventReady: invalid, EventStop: invalid,
			EventExitClean: StateStopped, EventExitError: StateStopped, EventSleep: invalid,
		},
		StateCrashed: {
			EventStart: StateStarting, EventReady: invalid, EventStop: invalid,
			EventExitClean: invalid, EventExitError: invalid, EventSleep: invalid,
		},
		// A wake is a start; Stop lets the port go.
		StateSleeping: {
			EventStart: StateStarting, EventReady: invalid, EventStop: StateStopped,
			EventExitClean: invalid, EventExitError: invalid, EventSleep: invalid,
		},
	}
	for _, from := range States() {
		for _, ev := range []Event{EventStart, EventReady, EventStop, EventExitClean, EventExitError, EventSleep} {
			t.Run(string(from)+"/"+ev.String(), func(t *testing.T) {
				wantState := want[from][ev]
				got, err := Transition(from, ev)
				if wantState == invalid {
					if !errors.Is(err, ErrInvalidTransition) {
						t.Fatalf("Transition(%s, %s) = %q, %v; want ErrInvalidTransition", from, ev, got, err)
					}
					if got != from {
						t.Errorf("refused Transition(%s, %s) changed state to %q", from, ev, got)
					}
					return
				}
				if err != nil || got != wantState {
					t.Errorf("Transition(%s, %s) = %q, %v; want %q", from, ev, got, err, wantState)
				}
			})
		}
	}
}

func TestStateValid(t *testing.T) {
	tests := []struct {
		give State
		want bool
	}{
		{give: StateStopped, want: true},
		{give: StateStarting, want: true},
		{give: StateRunning, want: true},
		{give: StateStopping, want: true},
		{give: StateCrashed, want: true},
		{give: StateSleeping, want: true},
		{give: "", want: false},
		{give: "waking", want: false},
	}
	for _, tt := range tests {
		t.Run(string(tt.give), func(t *testing.T) {
			if got := tt.give.Valid(); got != tt.want {
				t.Errorf("State(%q).Valid() = %t, want %t", tt.give, got, tt.want)
			}
		})
	}
}

func TestStateActive(t *testing.T) {
	tests := []struct {
		give State
		want bool
	}{
		{give: StateStopped, want: false},
		{give: StateStarting, want: true},
		{give: StateRunning, want: true},
		{give: StateStopping, want: true},
		{give: StateCrashed, want: false},
		{give: StateSleeping, want: false},
	}
	for _, tt := range tests {
		t.Run(string(tt.give), func(t *testing.T) {
			if got := tt.give.Active(); got != tt.want {
				t.Errorf("State(%q).Active() = %t, want %t", tt.give, got, tt.want)
			}
		})
	}
}
