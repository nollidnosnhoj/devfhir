package validation

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/gofhir/fhirpath"
	"github.com/gofhir/fhirpath/eval"
	"github.com/gofhir/fhirpath/types"
)

type validationRun struct {
	ctx         context.Context
	root        *eval.Context
	terminology *service
	results     map[terminologyKey]bool
	err         error
}

type invariant struct {
	Key, Human, Severity, Expression string
	compiled                         *fhirpath.Expression
}

func (run *validationRun) evaluate(constraints []invariant, value any, path string, issues *[]Issue) {
	if len(constraints) == 0 || run.err != nil {
		return
	}
	data, err := json.Marshal(value)
	if err != nil {
		run.err = err
		return
	}
	focus, err := types.JSONToCollection(data)
	if err != nil {
		run.err = err
		return
	}
	ctx := run.root.WithThis(focus)
	for _, c := range constraints {
		if len(*issues) >= maxFindings {
			return
		}
		result, err := c.compiled.EvaluateWithContext(ctx)
		if err != nil {
			run.err = fmt.Errorf("evaluating %s at %s: %w", c.Key, path, err)
			return
		}
		if len(result) == 0 {
			continue
		}
		ok, boolean := result.SingletonBoolean()
		if !boolean {
			run.err = fmt.Errorf("invariant %s at %s did not return a boolean", c.Key, path)
			return
		}
		if !ok {
			msg := c.Human
			if msg == "" {
				msg = c.Expression
			}
			*issues = append(*issues, Issue{c.Severity, "invariant", c.Key + ": " + msg, []string{path}})
		}
	}
}

func (r *registry) startRun(ctx context.Context, body Resource) (*validationRun, context.CancelFunc, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	run := &validationRun{ctx: ctx, terminology: r.terminology}
	if r.fhirPath {
		data, err := json.Marshal(body)
		if err != nil {
			cancel()
			return nil, nil, err
		}
		run.root = eval.NewContext(data)
		run.root.SetContext(ctx)
		run.root.SetLimit("maxDepth", 100)
		run.root.SetLimit("maxCollectionSize", 10000)
	}
	return run, cancel, nil
}

func compileInvariants(constraints []invariant) ([]invariant, error) {
	var out []invariant
	for _, c := range constraints {
		if c.Expression == "" {
			continue
		}
		if c.Severity == "" {
			c.Severity = "error"
		}
		if c.Severity != "error" && c.Severity != "warning" {
			return nil, fmt.Errorf("unsupported severity for constraint %s", c.Key)
		}
		expr, err := fhirpath.Compile(c.Expression)
		if err != nil {
			return nil, fmt.Errorf("invariant %s: %w", c.Key, err)
		}
		c.compiled = expr
		out = append(out, c)
	}
	return out, nil
}
