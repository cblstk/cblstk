package nodeapi

import (
	"errors"
	"fmt"
)

// State is a server's lifecycle state.
type State string

// The lifecycle states. A server is stopped, crashed or sleeping when no
// process exists, and starting, running or stopping while one does. A
// sleeping server's node holds its port, and a player joining starts it.
const (
	StateStopped  State = "stopped"
	StateStarting State = "starting"
	StateRunning  State = "running"
	StateStopping State = "stopping"
	StateCrashed  State = "crashed"
	StateSleeping State = "sleeping"
)

// States returns every lifecycle state, in lifecycle order.
func States() []State {
	return []State{StateStopped, StateStarting, StateRunning, StateStopping, StateCrashed, StateSleeping}
}

// Valid reports whether s is one of the lifecycle states.
func (s State) Valid() bool {
	switch s {
	case StateStopped, StateStarting, StateRunning, StateStopping, StateCrashed, StateSleeping:
		return true
	}
	return false
}

// Active reports whether a server process exists in state s.
func (s State) Active() bool {
	return s == StateStarting || s == StateRunning || s == StateStopping
}

// Event is something that moves a server between states.
type Event int

// The lifecycle events.
const (
	EventStart     Event = iota + 1 // a start was requested
	EventReady                      // the server logged its "Done (...)! For help" line
	EventStop                       // a stop was requested
	EventExitClean                  // the process exited with code 0
	EventExitError                  // the process exited with another code or a signal
	EventSleep                      // a stopped server was put to sleep
)

func (e Event) String() string {
	switch e {
	case EventStart:
		return "start"
	case EventReady:
		return "ready"
	case EventStop:
		return "stop"
	case EventExitClean:
		return "exit-clean"
	case EventExitError:
		return "exit-error"
	case EventSleep:
		return "sleep"
	}
	return fmt.Sprintf("Event(%d)", int(e))
}

// ErrInvalidTransition is returned when an event is not allowed in a state.
var ErrInvalidTransition = errors.New("invalid state transition")

// transitions holds every allowed move. Anything missing is refused.
var transitions = map[State]map[Event]State{
	StateStopped: {EventStart: StateStarting, EventSleep: StateSleeping},
	StateCrashed: {EventStart: StateStarting},
	// A wake is an ordinary start, and Stop means off.
	StateSleeping: {EventStart: StateStarting, EventStop: StateStopped},
	StateStarting: {
		EventReady:     StateRunning,
		EventStop:      StateStopping,
		EventExitClean: StateStopped,
		EventExitError: StateCrashed,
	},
	StateRunning: {
		EventStop:      StateStopping,
		EventExitClean: StateStopped,
		EventExitError: StateCrashed,
	},
	// A requested stop ends in stopped even when the process had to be killed.
	StateStopping: {
		EventExitClean: StateStopped,
		EventExitError: StateStopped,
	},
}

// Transition returns the state that event ev leads to from state s. A refused
// event returns s unchanged and an error wrapping ErrInvalidTransition.
func Transition(s State, ev Event) (State, error) {
	if next, ok := transitions[s][ev]; ok {
		return next, nil
	}
	return s, fmt.Errorf("%s in state %s: %w", ev, s, ErrInvalidTransition)
}
