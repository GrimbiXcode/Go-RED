// Package function provides the Function node implementation: a goja
// JavaScript runtime that runs the configured code for every message
// received and sends the result on its single output.
package function

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/dop251/goja"
)

type FunctionNode struct {
	config       FunctionConfig
	vm           *goja.Runtime
	mu           sync.Mutex
	compiledFunc goja.Callable
	hasError     bool
	errorMessage string
}

type FunctionConfig struct {
	Code   string `json:"code"`
	UseMsg bool   `json:"useMsg"`
}

func NewFunctionNode() *FunctionNode {
	return &FunctionNode{
		config:       FunctionConfig{Code: "return input;", UseMsg: false},
		vm:           nil,
		compiledFunc: nil,
		hasError:     false,
		errorMessage: "",
	}
}

// Receive implements registry.InputNode: it runs the code with the message
// and sends the result on port 0.
func (n *FunctionNode) Receive(_ context.Context, msg registry.Msg, out registry.Output) error {
	result, err := n.run(msg)
	if err != nil {
		return err
	}
	out.Send(0, result)
	return nil
}

// run executes the compiled code for input and returns the outgoing message:
// the returned object, {"payload": value} for any other return value, or
// input itself when the code returns undefined.
func (n *FunctionNode) run(input registry.Msg) (registry.Msg, error) {
	n.mu.Lock()
	defer n.mu.Unlock()

	if n.hasError {
		return nil, errors.New("JavaScript compilation error: " + n.errorMessage)
	}

	if n.config.UseMsg {
		msgObj := n.vm.NewObject()
		setObjectProperty(n.vm, msgObj, "payload", input["payload"])
		setObjectProperty(n.vm, msgObj, "topic", input["topic"])
		for k, v := range input {
			if k != "payload" && k != "topic" {
				setObjectProperty(n.vm, msgObj, k, v)
			}
		}
		n.vm.Set("msg", msgObj)
	} else {
		n.vm.Set("input", input)
	}

	val, err := n.compiledFunc(n.vm.GlobalObject(), n.vm.ToValue(input))
	if err != nil {
		return nil, errors.New("JavaScript execution error: " + err.Error())
	}

	if val == nil || goja.IsUndefined(val) {
		return input, nil
	}

	export := val.Export()
	if result, ok := export.(map[string]interface{}); ok {
		return result, nil
	}

	return map[string]interface{}{"payload": export}, nil
}

func (n *FunctionNode) compileCode() error {
	n.vm = goja.New()
	n.setupSafeGlobals(n.vm)

	fullCode := "function process() {" + n.config.Code + "}"
	program, err := goja.Compile("", fullCode, false)
	if err != nil {
		n.hasError = true
		n.errorMessage = err.Error()
		return err
	}

	_, err = n.vm.RunProgram(program)
	if err != nil {
		n.hasError = true
		n.errorMessage = err.Error()
		return err
	}

	processFunc := n.vm.Get("process")
	if processFunc == nil || goja.IsUndefined(processFunc) {
		n.hasError = true
		n.errorMessage = "process function not found"
		return errors.New("process function not found in JavaScript code")
	}

	if callable, ok := goja.AssertFunction(processFunc); ok {
		n.compiledFunc = callable
	} else {
		n.hasError = true
		n.errorMessage = "process is not a function"
		return errors.New("process is not a function")
	}
	n.hasError = false
	n.errorMessage = ""
	return nil
}

func (n *FunctionNode) setupSafeGlobals(vm *goja.Runtime) {
	math := vm.NewObject()
	math.Set("abs", vm.ToValue(func(x float64) float64 { return abs(x) }))
	math.Set("ceil", vm.ToValue(func(x float64) float64 { return ceil(x) }))
	math.Set("floor", vm.ToValue(func(x float64) float64 { return floor(x) }))
	math.Set("round", vm.ToValue(func(x float64) float64 { return round(x) }))
	math.Set("max", vm.ToValue(func(args ...float64) float64 {
		max := args[0]
		for _, v := range args[1:] {
			if v > max {
				max = v
			}
		}
		return max
	}))
	math.Set("min", vm.ToValue(func(args ...float64) float64 {
		min := args[0]
		for _, v := range args[1:] {
			if v < min {
				min = v
			}
		}
		return min
	}))
	vm.Set("Math", math)

	console := vm.NewObject()
	console.Set("log", vm.ToValue(func(args ...interface{}) { log.Println(fmt.Sprint(args...)) }))
	console.Set("error", vm.ToValue(func(args ...interface{}) { log.Println("ERROR: " + fmt.Sprint(args...)) }))
	vm.Set("console", console)
}

func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}
func ceil(x float64) float64  { return float64(int64(x + 0.5)) }
func floor(x float64) float64 { return float64(int64(x)) }
func round(x float64) float64 { return float64(int64(x + 0.5)) }

func setObjectProperty(vm *goja.Runtime, obj *goja.Object, key string, value interface{}) error {
	val := vm.ToValue(value)
	return obj.Set(key, val)
}

// Validate checks the code and compiles it.
func (n *FunctionNode) Validate() error {
	if n.config.Code == "" {
		return errors.New("code cannot be empty")
	}
	return n.compileCode()
}

// SetConfig implements registry.Node.
func (n *FunctionNode) SetConfig(config map[string]interface{}) error {
	if code, ok := config["code"].(string); ok {
		n.config.Code = code
		n.mu.Lock()
		n.hasError = false
		n.errorMessage = ""
		n.mu.Unlock()
	}
	if useMsg, ok := config["useMsg"].(bool); ok {
		n.config.UseMsg = useMsg
	}
	return n.Validate()
}

func (n *FunctionNode) GetError() (bool, string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.hasError, n.errorMessage
}

func init() {
	reg := registry.GetGlobalRegistry()
	err := reg.RegisterFactory("function", func() registry.Node {
		return NewFunctionNode()
	}, registry.NodeMetadata{
		ID:          "function",
		Type:        "function",
		Name:        "Function",
		Description: "Executes JavaScript code to process messages",
		Category:    "function",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Input message", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "Output message", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"code": {
					Type:        "string",
					Description: "JavaScript code to execute",
					Default:     "return input;",
					Label:       "Function",
					Order:       1,
					Widget:      "code",
					Language:    "javascript",
				},
				"useMsg": {
					Type:        "boolean",
					Description: "Use msg object instead of input",
					Default:     false,
					Label:       "Expose the message as msg",
					Order:       2,
					Widget:      "boolean",
				},
			},
			Required: []string{"code"},
		},
		Help: "**Runs JavaScript** for every message.\n\nWith *Expose the message as msg* on, the code sees the whole message as `msg` and returns it (`msg.payload = 1; return msg;`). Otherwise it receives the payload as `input` and returns the new payload. Return `null` to drop the message. `flow.get/set` and `global.get/set` reach the context stores.",
		Icon: "code",
		Tags: []string{"function", "javascript", "script", "process"},
	})
	if err != nil {
		panic(err)
	}
}
