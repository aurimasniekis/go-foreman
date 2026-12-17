package triggers

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/vm"
)

// MaxCondition is the longest condition a trigger may have, in bytes.
const MaxCondition = 2000

// maxConditionNodes bounds a condition's size after parsing, so a short text
// cannot unfold into a large program.
const maxConditionNodes = 500

// webhookEnv and pulseEnv are the names a condition of a kind may use: the
// same data its input mapping's placeholders see. Their contents are JSON, so
// they are typed loosely: a field that is missing is nil.
type webhookEnv struct {
	Payload any            `expr:"payload"`
	Headers map[string]any `expr:"headers"`
	Query   map[string]any `expr:"query"`
	Trigger map[string]any `expr:"trigger"`
}

type pulseEnv struct {
	Event   map[string]any `expr:"event"`
	Trigger map[string]any `expr:"trigger"`
}

// conditionEnv is the environment of a kind, filled from a delivery's data.
func conditionEnv(kind string, data map[string]any) (any, bool) {
	m := func(k string) map[string]any { v, _ := data[k].(map[string]any); return v }
	switch kind {
	case KindWebhook:
		return webhookEnv{Payload: data["payload"], Headers: m("headers"), Query: m("query"), Trigger: m("trigger")}, true
	case KindPulse:
		return pulseEnv{Event: m("event"), Trigger: m("trigger")}, true
	}
	return nil, false
}

// compileCondition checks a condition of a kind of trigger and prepares it.
// It must be an expr-lang expression that gives true or false.
func compileCondition(kind, src string) (*vm.Program, error) {
	env, ok := conditionEnv(kind, nil)
	if !ok {
		return nil, errors.New("only webhooks and Pulse triggers have a condition")
	}
	if len(src) > MaxCondition || !utf8.ValidString(src) {
		return nil, fmt.Errorf("must be at most %d bytes of UTF-8", MaxCondition)
	}
	p, err := expr.Compile(src, expr.Env(env), expr.AsBool(), expr.MaxNodes(maxConditionNodes))
	if err != nil {
		return nil, errors.New(conditionError(err))
	}
	return p, nil
}

// matches says whether a delivery's data meets the trigger's condition. An
// empty condition always does. A condition that cannot be evaluated, such as
// one comparing a missing field with a number, does not match, and the error
// says why.
func matches(kind, src string, data map[string]any) (bool, error) {
	if strings.TrimSpace(src) == "" {
		return true, nil
	}
	p, err := compileCondition(kind, src)
	if err != nil {
		return false, err
	}
	env, _ := conditionEnv(kind, data)
	out, err := expr.Run(p, env)
	if err != nil {
		return false, errors.New(conditionError(err))
	}
	ok, isBool := out.(bool)
	if !isBool {
		return false, fmt.Errorf("it gave %v, not true or false", out)
	}
	return ok, nil
}

// conditionError is the first line of an expr error: the rest repeats the
// expression with a marker, which the editor shows on its own.
func conditionError(err error) string {
	msg, _, _ := strings.Cut(err.Error(), "\n")
	msg = strings.TrimSpace(msg)
	// AsBool's check of a result known only when it runs.
	if rest, ok := strings.CutPrefix(msg, "invalid operation: bool("); ok {
		if typ, _, ok := strings.Cut(rest, ")"); ok {
			return fmt.Sprintf("it gave a value of type %s, not true or false", typ)
		}
	}
	return msg
}

// ConditionCheck is a condition to try on a sample delivery.
type ConditionCheck struct {
	Kind      string `json:"kind" enum:"webhook,pulse"`
	Condition string `json:"condition" maxLength:"2000"`
	// Data is what the condition sees, as a delivery would give it.
	Data map[string]any `json:"data" doc:"The names the condition sees, as a delivery gives them: payload, headers and query for webhooks; event (with id, type, subject, source, time and data) for Pulse; trigger"`
}

// ConditionResult says what a condition gave on a sample.
type ConditionResult struct {
	Matched bool   `json:"matched" doc:"The condition is true: the delivery would start a run"`
	Error   string `json:"error,omitempty" doc:"Why the condition could not be evaluated on the sample; such a delivery starts no run"`
}

// CheckCondition tries a condition on a sample delivery. A condition that
// does not compile is refused as invalid.
func CheckCondition(c ConditionCheck) (ConditionResult, error) {
	src := strings.TrimSpace(c.Condition)
	if src == "" {
		return ConditionResult{Matched: true}, nil
	}
	if _, err := compileCondition(c.Kind, src); err != nil {
		var v apperr.Validation
		v.Add("condition", "%s", err.Error())
		return ConditionResult{}, v.Err()
	}
	ok, err := matches(c.Kind, src, c.Data)
	if err != nil {
		return ConditionResult{Error: err.Error()}, nil //nolint:nilerr // an evaluation error is the answer, not a failure
	}
	return ConditionResult{Matched: ok}, nil
}
