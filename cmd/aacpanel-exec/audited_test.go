package main

import (
	"os"
	"reflect"
	"regexp"
	"testing"

	"aacpanel/internal/action"
	"aacpanel/internal/executor"
)

// askedOfTheExecutor are the interfaces the server of actions asks its
// executor for, by name as server.go names them.
var askedOfTheExecutor = map[string]reflect.Type{
	"AgyModelsAsker":      reflect.TypeFor[action.AgyModelsAsker](),
	"Asker":               reflect.TypeFor[action.Asker](),
	"Capable":             reflect.TypeFor[action.Capable](),
	"CardDrafter":         reflect.TypeFor[action.CardDrafter](),
	"ChecklistAsker":      reflect.TypeFor[action.ChecklistAsker](),
	"ChildAsker":          reflect.TypeFor[action.ChildAsker](),
	"ChildrenAsker":       reflect.TypeFor[action.ChildrenAsker](),
	"CodexModelsAsker":    reflect.TypeFor[action.CodexModelsAsker](),
	"CommandsAsker":       reflect.TypeFor[action.CommandsAsker](),
	"Converter":           reflect.TypeFor[action.Converter](),
	"GuardKeeper":         reflect.TypeFor[action.GuardKeeper](),
	"HeadroomAsker":       reflect.TypeFor[action.HeadroomAsker](),
	"HeavyAsker":          reflect.TypeFor[action.HeavyAsker](),
	"Homes":               reflect.TypeFor[action.Homes](),
	"IntentAsker":         reflect.TypeFor[action.IntentAsker](),
	"McpAsker":            reflect.TypeFor[action.McpAsker](),
	"ModelsAsker":         reflect.TypeFor[action.ModelsAsker](),
	"Mover":               reflect.TypeFor[action.Mover](),
	"Opener":              reflect.TypeFor[action.Opener](),
	"OpeningAsker":        reflect.TypeFor[action.OpeningAsker](),
	"PluginAsker":         reflect.TypeFor[action.PluginAsker](),
	"PluginRunner":        reflect.TypeFor[action.PluginRunner](),
	"ProcessesAsker":      reflect.TypeFor[action.ProcessesAsker](),
	"QuestionAsker":       reflect.TypeFor[action.QuestionAsker](),
	"RecoveryOpener":      reflect.TypeFor[action.RecoveryOpener](),
	"Restarter":           reflect.TypeFor[action.Restarter](),
	"SecretsAsker":        reflect.TypeFor[action.SecretsAsker](),
	"SetupAsker":          reflect.TypeFor[action.SetupAsker](),
	"SideAsker":           reflect.TypeFor[action.SideAsker](),
	"SleepingAlarmsAsker": reflect.TypeFor[action.SleepingAlarmsAsker](),
	"StatusAsker":         reflect.TypeFor[action.StatusAsker](),
	"TermsAsker":          reflect.TypeFor[action.TermsAsker](),
	"WindowAsker":         reflect.TypeFor[action.WindowAsker](),
}

// The executor runs wrapped in audited, so whatever the server asks of the
// executor that the executor does, the wrapper passes on: a method the
// wrapper lacks makes the server answer that the executor cannot, while every
// test of the executor itself is green.
func TestTheAuditedExecutorPassesOnWhatTheServerAsks(t *testing.T) {
	src, err := os.ReadFile("../../internal/action/server.go")
	if err != nil {
		t.Fatal(err)
	}
	asked := regexp.MustCompile(`s\.exec\.\((\w+)\)`).FindAllStringSubmatch(string(src), -1)
	if len(asked) == 0 {
		t.Fatal("server.go asks its executor for nothing: the test reads the wrong file")
	}
	for _, m := range asked {
		if _, ok := askedOfTheExecutor[m[1]]; !ok {
			t.Errorf("the server asks its executor for %s, which this test does not know", m[1])
		}
	}
	real, wrapped := reflect.TypeFor[*executor.Executor](), reflect.TypeFor[audited]()
	for name, asked := range askedOfTheExecutor {
		if real.Implements(asked) && !wrapped.Implements(asked) {
			t.Errorf("the executor is %s, and audited does not pass it on", name)
		}
	}
}
