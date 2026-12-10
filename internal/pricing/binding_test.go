package pricing

import (
	"testing"

	"github.com/daemonx666/code-speed/internal/usage"
)

func TestBindingUsesActiveRatesAndKeepsSourceScope(t *testing.T) {
	binding := Binding{Source: usage.Codex, Model: "unrecognized-test-model", Target: "gpt-6.2-astra"}
	c := &Custom{}
	if err := Bundled.WithBinding(c, binding); err != nil {
		t.Fatal(err)
	}
	table, err := Bundled.With(c)
	if err != nil {
		t.Fatal(err)
	}
	response := usage.Response{Source: usage.Codex, Model: binding.Model, Tokens: usage.Tokens{Input: 1000, Output: 10}}
	target := response
	target.Model = binding.Target
	if cost, want := table.ResponseCost(response), table.ResponseCost(target); !cost.Known || cost != want {
		t.Fatalf("bound cost = %+v, want %+v", cost, want)
	}
	response.Source = usage.ClaudeCode
	if table.ResponseCost(response).Known {
		t.Fatal("binding leaked to another tool")
	}

	upstream, err := Load([]byte(`{"schema":1,"version":1,"models":[
	  {"id":"gpt-6.2-astra","prices":{"input":2,"output":3}},
	  {"id":"unrecognized-test-model","prices":{"input":5,"output":10}}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	next, err := upstream.With(c)
	if err != nil {
		t.Fatal(err)
	}
	response.Source = usage.Codex
	if cost, want := next.ResponseCost(response), upstream.ResponseCost(response); !cost.Known || cost != want {
		t.Fatalf("upstream price must take precedence: got %+v, want %+v", cost, want)
	}
}
