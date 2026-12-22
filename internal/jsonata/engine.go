package jsonata

import (
	"context"
	"fmt"
	"time"
)

// evaluate runs a parsed expression. input and the bindings are evaluator
// values (norm has been applied); maxDepth bounds nesting (0: unbounded).
func evaluate(ctx context.Context, ast *node, input any, bindings map[string]any, maxDepth int) (result any, err error) {
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(*Error)
			if !ok {
				e = &Error{Message: fmt.Sprintf("evaluation failed: %v", r)}
			}
			result, err = nil, e
		}
	}()
	ev := &evaluator{ctx: ctx, maxDepth: maxDepth, timestamp: time.Now()}
	root := ev.newFrame(nil)
	for k, v := range bindings {
		root.bind(k, v)
	}
	if a, ok := input.(*array); ok && !a.sequence {
		input = &array{items: []any{a}, sequence: true, outerWrapper: true}
	}
	root.bind("$", input)
	ev.root = root
	result, err = ev.eval(ast, input, root)
	if err != nil {
		if e, ok := err.(*Error); ok {
			e.populateMessage()
		}
		return nil, err
	}
	return result, nil
}
