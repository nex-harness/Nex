package workflow

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
	"github.com/evanw/esbuild/pkg/api"
)

// StepStatus represents the lifecycle state of a single dynamic workflow step.
type StepStatus string

const (
	StepRunning   StepStatus = "running"
	StepCompleted StepStatus = "completed"
	StepFailed    StepStatus = "failed"
)

// StepEvent is emitted whenever a dynamic workflow starts, updates, or finishes a step.
type StepEvent struct {
	WorkflowName string     `json:"workflow_name"`
	StepID       string     `json:"step_id"`
	StepName     string     `json:"step_name"`
	Status       StepStatus `json:"status"`
	DurationMS   int64      `json:"duration_ms,omitempty"`
	Output       string     `json:"output,omitempty"`
	Error        string     `json:"error,omitempty"`
}

// RuntimeCallbacks connects a dynamic code workflow sandbox to Runner capabilities.
type RuntimeCallbacks struct {
	RunBash    func(ctx context.Context, command string) (string, error)
	RunAgent   func(ctx context.Context, prompt string) (string, error)
	OnStep     func(ev StepEvent)
	OnLog      func(line string)
}

// RunResult captures the final outcome of a dynamic code workflow execution.
type RunResult struct {
	Output string   `json:"output"`
	Logs   []string `json:"logs,omitempty"`
}

// CompileTypeScript transpiles TS/JS workflow source into plain CommonJS-free JS suitable for goja.
func CompileTypeScript(src string) (string, error) {
	res := api.Transform(src, api.TransformOptions{
		Loader: api.LoaderTS,
		Target: api.ES2020,
		Format: api.FormatDefault,
	})
	if len(res.Errors) > 0 {
		return "", fmt.Errorf("workflow compile error: %s", res.Errors[0].Text)
	}
	return string(res.Code), nil
}

// ExecuteCodeWorkflow compiles (if needed) and runs a JS/TS workflow script inside a goja sandbox,
// exposing `wf.step`, `wf.bash`, `wf.agent`, `wf.log`, `wf.args`, and `wf.state`.
func ExecuteCodeWorkflow(ctx context.Context, def Definition, args string, cb RuntimeCallbacks) (*RunResult, error) {
	jsCode, err := CompileTypeScript(def.Body)
	if err != nil {
		return nil, err
	}

	vm := goja.New()
	var (
		mu       sync.Mutex
		logs     []string
		stateMap = make(map[string]any)
		stepSeq  int
	)

	// Interrupt VM if context is cancelled.
	doneCh := make(chan struct{})
	defer close(doneCh)
	go func() {
		select {
		case <-ctx.Done():
			vm.Interrupt(ctx.Err())
		case <-doneCh:
		}
	}()

	emitStep := func(ev StepEvent) {
		if cb.OnStep != nil {
			cb.OnStep(ev)
		}
	}

	wfObj := vm.NewObject()
	_ = wfObj.Set("name", def.Name)
	_ = wfObj.Set("args", strings.TrimSpace(args))

	_ = wfObj.Set("log", func(call goja.FunctionCall) goja.Value {
		parts := make([]string, 0, len(call.Arguments))
		for _, a := range call.Arguments {
			parts = append(parts, a.String())
		}
		line := strings.Join(parts, " ")
		mu.Lock()
		logs = append(logs, line)
		mu.Unlock()
		if cb.OnLog != nil {
			cb.OnLog(line)
		}
		return goja.Undefined()
	})

	_ = wfObj.Set("bash", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			panic(vm.NewTypeError("wf.bash(command) requires a command string"))
		}
		cmd := call.Arguments[0].String()
		if cb.RunBash == nil {
			panic(vm.NewGoError(fmt.Errorf("bash runner is not available")))
		}
		out, err := cb.RunBash(ctx, cmd)
		if err != nil {
			panic(vm.NewGoError(fmt.Errorf("bash failed: %w\n%s", err, out)))
		}
		return vm.ToValue(out)
	})

	_ = wfObj.Set("agent", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			panic(vm.NewTypeError("wf.agent(prompt) requires a prompt string"))
		}
		prompt := call.Arguments[0].String()
		if cb.RunAgent == nil {
			panic(vm.NewGoError(fmt.Errorf("agent runner is not available")))
		}
		out, err := cb.RunAgent(ctx, prompt)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return vm.ToValue(out)
	})

	_ = wfObj.Set("step", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			panic(vm.NewTypeError("wf.step(name, fn) requires name and callback function"))
		}
		stepName := call.Arguments[0].String()
		fn, ok := goja.AssertFunction(call.Arguments[1])
		if !ok {
			panic(vm.NewTypeError("wf.step second argument must be a function"))
		}
		mu.Lock()
		stepSeq++
		stepID := fmt.Sprintf("step_%d", stepSeq)
		mu.Unlock()

		start := time.Now()
		emitStep(StepEvent{
			WorkflowName: def.Name,
			StepID:       stepID,
			StepName:     stepName,
			Status:       StepRunning,
		})

		val, err := fn(goja.Undefined())
		dur := time.Since(start).Milliseconds()
		if err != nil {
			emitStep(StepEvent{
				WorkflowName: def.Name,
				StepID:       stepID,
				StepName:     stepName,
				Status:       StepFailed,
				DurationMS:   dur,
				Error:        err.Error(),
			})
			panic(vm.NewGoError(err))
		}
		outStr := ""
		if val != nil && !goja.IsUndefined(val) && !goja.IsNull(val) {
			outStr = val.String()
			if len(outStr) > 2000 {
				outStr = outStr[:2000] + "…"
			}
		}
		emitStep(StepEvent{
			WorkflowName: def.Name,
			StepID:       stepID,
			StepName:     stepName,
			Status:       StepCompleted,
			DurationMS:   dur,
			Output:       outStr,
		})
		return val
	})

	stateObj := vm.NewObject()
	_ = stateObj.Set("get", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			return goja.Undefined()
		}
		mu.Lock()
		v := stateMap[call.Arguments[0].String()]
		mu.Unlock()
		return vm.ToValue(v)
	})
	_ = stateObj.Set("set", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			return goja.Undefined()
		}
		mu.Lock()
		stateMap[call.Arguments[0].String()] = call.Arguments[1].Export()
		mu.Unlock()
		return goja.Undefined()
	})
	_ = wfObj.Set("state", stateObj)

	_ = vm.Set("wf", wfObj)

	wrapped := fmt.Sprintf("(function() {\n%s\n})()", jsCode)
	val, err := vm.RunString(wrapped)
	if err != nil {
		return &RunResult{Logs: logs}, fmt.Errorf("workflow %q failed: %w", def.Name, err)
	}

	outStr := ""
	if val != nil && !goja.IsUndefined(val) && !goja.IsNull(val) {
		outStr = val.String()
	}
	return &RunResult{
		Output: outStr,
		Logs:   logs,
	}, nil
}
