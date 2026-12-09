// Package workflow defines PulseFn's Step Functions-compatible workflow DSL,
// validation rules, execution records, and Dapr state/pubsub abstractions.
package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// StateType enumerates supported Step Functions state types.
type StateType string

const (
	StateTask     StateType = "Task"
	StateChoice   StateType = "Choice"
	StateParallel StateType = "Parallel"
	StateWait     StateType = "Wait"
	StatePass     StateType = "Pass"
	StateSucceed  StateType = "Succeed"
	StateFail     StateType = "Fail"
)

// ExecutionStatus represents the lifecycle state of a workflow execution.
type ExecutionStatus string

const (
	StatusRunning         ExecutionStatus = "Running"
	StatusWaitingCallback ExecutionStatus = "WaitingCallback"
	StatusSucceeded       ExecutionStatus = "Succeeded"
	StatusFailed          ExecutionStatus = "Failed"
)

// WorkflowSpec defines a Step Functions-style state machine.
type WorkflowSpec struct {
	Name     string               `json:"name"`
	Comment  string               `json:"comment,omitempty"`
	Schedule string               `json:"schedule,omitempty"`
	StartAt  string               `json:"startAt"`
	States   map[string]StateSpec `json:"states"`
}

// BranchSpec defines a sub-state-machine inside a Parallel state.
type BranchSpec struct {
	StartAt string               `json:"startAt"`
	States  map[string]StateSpec `json:"states"`
}

// RetryRule configures retry behavior on a Task state.
type RetryRule struct {
	MaxAttempts     int     `json:"maxAttempts,omitempty"`
	IntervalSeconds int     `json:"intervalSeconds,omitempty"`
	BackoffRate     float64 `json:"backoffRate,omitempty"`
}

// CatchRule routes Task failures to a fallback state.
type CatchRule struct {
	Next string `json:"next"`
}

// ChoiceRule evaluates a JSONPath-like field condition (e.g. "$.amount").
type ChoiceRule struct {
	Variable           string   `json:"variable"`
	StringEquals       *string  `json:"stringEquals,omitempty"`
	NumericGreaterThan *float64 `json:"numericGreaterThan,omitempty"`
	NumericLessThan    *float64 `json:"numericLessThan,omitempty"`
	BooleanEquals      *bool    `json:"booleanEquals,omitempty"`
	Next               string   `json:"next"`
}

// StateSpec defines a single state within a workflow.
type StateSpec struct {
	Type           StateType       `json:"type"`
	Resource       string          `json:"resource,omitempty"`
	Mode           string          `json:"mode,omitempty"`        // "sync" (default) or "async"
	Protocol       string          `json:"protocol,omitempty"`    // "http" (default) or "cloudevents"
	EventType      string          `json:"eventType,omitempty"`   // CloudEvents ce-type
	EventSource    string          `json:"eventSource,omitempty"` // CloudEvents ce-source
	Topic          string          `json:"topic,omitempty"`       // Dapr pubsub topic for async Task
	Next           string          `json:"next,omitempty"`
	End            bool            `json:"end,omitempty"`
	Default        string          `json:"default,omitempty"`
	Choices        []ChoiceRule    `json:"choices,omitempty"`
	Branches       []BranchSpec    `json:"branches,omitempty"`
	Seconds        int             `json:"seconds,omitempty"`
	TimeoutSeconds int             `json:"timeoutSeconds,omitempty"`
	Result         json.RawMessage `json:"result,omitempty"`
	Retry          []RetryRule     `json:"retry,omitempty"`
	Catch          []CatchRule     `json:"catch,omitempty"`
	Error          string          `json:"error,omitempty"`
	Cause          string          `json:"cause,omitempty"`
}

// StepRecord captures the execution trace of an individual state.
type StepRecord struct {
	State      string          `json:"state"`
	Type       StateType       `json:"type"`
	Status     string          `json:"status"`
	StartedAt  time.Time       `json:"startedAt"`
	FinishedAt time.Time       `json:"finishedAt"`
	Error      string          `json:"error,omitempty"`
	Output     json.RawMessage `json:"output,omitempty"`
}

// ExecutionRecord stores the full state of a workflow execution in Dapr statestore.
type ExecutionRecord struct {
	ID               string          `json:"id"`
	WorkflowName     string          `json:"workflowName"`
	Status           ExecutionStatus `json:"status"`
	CurrentState     string          `json:"currentState,omitempty"`
	TaskToken        string          `json:"taskToken,omitempty"`
	CallbackDeadline *time.Time      `json:"callbackDeadline,omitempty"`
	Input            json.RawMessage `json:"input,omitempty"`
	Output           json.RawMessage `json:"output,omitempty"`
	Error            string          `json:"error,omitempty"`
	History          []StepRecord    `json:"history,omitempty"`
	CreatedAt        time.Time       `json:"createdAt"`
	UpdatedAt        time.Time       `json:"updatedAt"`
}

// ValidateWorkflow checks structural invariants of a WorkflowSpec.
func ValidateWorkflow(w WorkflowSpec) error {
	if w.Name == "" {
		return errors.New("workflow name is required")
	}
	return validateStateMachine(w.StartAt, w.States)
}

func validateStateMachine(startAt string, states map[string]StateSpec) error {
	if startAt == "" {
		return errors.New("startAt is required")
	}
	if len(states) == 0 {
		return errors.New("states map cannot be empty")
	}
	if _, ok := states[startAt]; !ok {
		return fmt.Errorf("startAt state %q does not exist in states", startAt)
	}

	for name, st := range states {
		if err := validateState(name, st, states); err != nil {
			return err
		}
	}
	return nil
}

func validateState(name string, st StateSpec, states map[string]StateSpec) error {
	switch st.Type {
	case StateTask:
		if st.Mode == "async" {
			if st.Topic == "" {
				return fmt.Errorf("state %q (async Task): topic is required", name)
			}
		} else if st.Resource == "" {
			return fmt.Errorf("state %q (Task): resource URL is required", name)
		}
		for i, c := range st.Catch {
			if _, ok := states[c.Next]; !ok {
				return fmt.Errorf("state %q catch[%d]: target %q does not exist", name, i, c.Next)
			}
		}
	case StateChoice:
		if len(st.Choices) == 0 {
			return fmt.Errorf("state %q (Choice): at least one choice rule is required", name)
		}
		for i, ch := range st.Choices {
			if ch.Variable == "" || ch.Next == "" {
				return fmt.Errorf("state %q choices[%d]: variable and next are required", name, i)
			}
			if _, ok := states[ch.Next]; !ok {
				return fmt.Errorf("state %q choices[%d]: target %q does not exist", name, i, ch.Next)
			}
		}
		if st.Default != "" {
			if _, ok := states[st.Default]; !ok {
				return fmt.Errorf("state %q default target %q does not exist", name, st.Default)
			}
		}
		return nil
	case StateParallel:
		if len(st.Branches) == 0 {
			return fmt.Errorf("state %q (Parallel): at least one branch is required", name)
		}
		for i, br := range st.Branches {
			if err := validateStateMachine(br.StartAt, br.States); err != nil {
				return fmt.Errorf("state %q branch[%d]: %w", name, i, err)
			}
		}
	case StateWait:
		if st.Seconds < 0 {
			return fmt.Errorf("state %q (Wait): seconds must be non-negative", name)
		}
	case StatePass, StateSucceed, StateFail:
	default:
		return fmt.Errorf("state %q: unsupported state type %q", name, st.Type)
	}

	if st.Type == StateSucceed || st.Type == StateFail {
		return nil
	}
	if !st.End && st.Next == "" {
		return fmt.Errorf("state %q: must set either end=true or next", name)
	}
	if st.Next != "" {
		if _, ok := states[st.Next]; !ok {
			return fmt.Errorf("state %q: next target %q does not exist", name, st.Next)
		}
	}
	return nil
}
