package qfile

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/goccy/go-yaml"

	"github.com/frodi-karlsson/onesie/internal/plan"
	"github.com/frodi-karlsson/onesie/internal/settingrow"
)

func loadQuestions(top yaml.MapSlice) (*File, error) {
	file := &File{}

	for _, item := range top {
		id := fmt.Sprintf("%v", item.Key)

		var err error

		// 'assert', 'abstain_if' and '$schema' are reserved question ids, so a top level key spelled
		// any of those ways is the file's gate or its editor's schema rather than a question.
		switch id {
		case "assert":
			file.Assert, err = readGate(id, item.Value)
		case "abstain_if":
			file.AbstainIf, err = readGate(id, item.Value)
		case "$schema":
			_, err = readGate(id, item.Value)
		default:
			var question plan.Question

			question, err = buildQuestion(id, item.Value)
			if err == nil {
				file.Questions = append(file.Questions, question)
			}
		}

		if err != nil {
			return nil, err
		}
	}

	return file, nil
}

func readGate(key string, value any) (string, error) {
	switch typed := value.(type) {
	case string:
		return typed, nil
	case bool:
		// An unquoted 'assert: true' reaches the loader as a Go bool, and it is the constant true.
		if key != "$schema" {
			return strconv.FormatBool(typed), nil
		}
	}

	return "", fmt.Errorf("'%s' must be a string, got %s", key, describe(value))
}

func buildQuestion(id string, value any) (plan.Question, error) {
	question := plan.Question{ID: id, Origin: plan.OriginFile}

	if text, ok := value.(string); ok {
		question.Instructions = text

		return question, nil
	}

	fields, ok := mapping(value)
	if !ok {
		return question, fmt.Errorf(
			"question '%s' must be a string or a mapping", id)
	}

	ask, found := lookup(fields, "ask")
	if !found {
		return question, fmt.Errorf("question '%s' has no 'ask'", id)
	}

	instructions, err := wireValue(ask)
	if err != nil {
		return question, fmt.Errorf("'ask' in question '%s' cannot be sent: %w", id, err)
	}

	question.Instructions = instructions

	yes, yesKey, hasYes, err := oneOf(id, fields, "yes_means", "true")
	if err != nil {
		return question, err
	}

	no, noKey, hasNo, err := oneOf(id, fields, "no_means", "false")
	if err != nil {
		return question, err
	}

	if hasYes || hasNo {
		criteria, err := readYesNo(id, yesKey, noKey, yes, no)
		if err != nil {
			return question, err
		}

		question.Criteria = criteria
	}

	if err := readShape(&question, fields, yesKey, noKey); err != nil {
		return question, err
	}

	if err := readPolicy(&question, fields); err != nil {
		return question, err
	}

	if err := checkKeys(id, fields); err != nil {
		return question, err
	}

	return question, nil
}

func readShape(question *plan.Question, fields yaml.MapSlice, yesKey, noKey string) error {
	id := question.ID

	pickValue, hasPick := lookup(fields, "pick")
	rateValue, hasRate := lookup(fields, "rate")

	boxValue, hasBox := lookup(fields, "box")
	if hasBox {
		if on, isBool := boxValue.(bool); !isBool || !on {
			return fmt.Errorf("'box' in question '%s' takes true", id)
		}
	}

	if hasBox && (hasPick || hasRate) {
		return fmt.Errorf(
			"question '%s' has more than one of 'pick', 'rate' and 'box'. "+
				"A question is one of pick, rate or box", id)
	}

	if hasPick && hasRate {
		return fmt.Errorf(
			"question '%s' has both 'pick' and 'rate'. A question is one or the other", id)
	}

	if err := checkShapeAndRubric(id, shapeKey(hasPick, hasRate, hasBox), yesKey, noKey); err != nil {
		return err
	}

	if hasPick {
		options, err := readPick(id, pickValue)
		if err != nil {
			return err
		}

		question.Shape = plan.Pick
		question.Options = options
	}

	if hasRate {
		levels, err := readRate(id, rateValue)
		if err != nil {
			return err
		}

		question.Shape = plan.Rate
		question.Levels = levels
		question.Labelled = true
	}

	if hasBox {
		question.Shape = plan.Box
		question.Boxed = true
	}

	return nil
}

func readYesNo(id, yesKey, noKey string, yes, no any) (*plan.YesNoCriteria, error) {
	for _, given := range []struct {
		key   string
		value any
	}{{yesKey, yes}, {noKey, no}} {
		if given.key != "" && given.value == nil {
			return nil, fmt.Errorf("'%s' in question '%s' must be a description, got null", given.key, id)
		}
	}

	wireYes, err := wireValue(yes)
	if err != nil {
		return nil, fmt.Errorf(
			"'%s' in question '%s' cannot be sent: %w", yesKey, id, err)
	}

	wireNo, err := wireValue(no)
	if err != nil {
		return nil, fmt.Errorf(
			"'%s' in question '%s' cannot be sent: %w", noKey, id, err)
	}

	return &plan.YesNoCriteria{Yes: wireYes, No: wireNo}, nil
}

func shapeKey(hasPick, hasRate, hasBox bool) string {
	switch {
	case hasPick:
		return "pick"
	case hasRate:
		return "rate"
	case hasBox:
		return "box"
	default:
		return ""
	}
}

func checkShapeAndRubric(id, shape, yesKey, noKey string) error {
	if shape == "" {
		return nil
	}

	rubric := yesKey
	if rubric == "" {
		rubric = noKey
	}

	if rubric == "" {
		return nil
	}

	// Dropping the rubric silently would leave the user believing it reached the API, and a
	// question file is written once and trusted afterwards.
	return fmt.Errorf(
		"question '%s' has both '%s' and '%s'. A question is one or the other",
		id, rubric, shape)
}

func readPick(id string, value any) ([]plan.Option, error) {
	if items, ok := mapping(value); ok {
		options := make([]plan.Option, 0, len(items))

		for _, item := range items {
			name := fmt.Sprintf("%v", item.Key)

			desc, err := wireValue(item.Value)
			if err != nil {
				return nil, fmt.Errorf(
					"'pick' option '%s' in question '%s' cannot be sent: %w", name, id, err)
			}

			options = append(options, plan.Option{
				Name: name,
				Desc: desc,
			})
		}

		return options, nil
	}

	names, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf(
			"'pick' in question '%s' must be a mapping of option to description, "+
				"or a sequence of option names", id)
	}

	options := make([]plan.Option, 0, len(names))

	for _, entry := range names {
		name, ok := entry.(string)
		if !ok {
			return nil, fmt.Errorf(
				"'pick' in question '%s' has a non string option name", id)
		}

		options = append(options, plan.Option{Name: name})
	}

	return options, nil
}

func readRate(id string, value any) ([]plan.Level, error) {
	if items, ok := mapping(value); ok {
		levels := make([]plan.Level, 0, len(items))

		for _, item := range items {
			label := fmt.Sprintf("%v", item.Key)

			desc, err := wireValue(item.Value)
			if err != nil {
				return nil, fmt.Errorf(
					"'rate' level '%s' in question '%s' cannot be sent: %w", label, id, err)
			}

			levels = append(levels, plan.Level{
				Label: label,
				Desc:  desc,
			})
		}

		return levels, nil
	}

	entries, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf(
			"'rate' in question '%s' must be a sequence of levels or a mapping of level to "+
				"description", id)
	}

	levels := make([]plan.Level, 0, len(entries))

	for _, entry := range entries {
		level, err := readLevel(id, entry)
		if err != nil {
			return nil, err
		}

		levels = append(levels, level)
	}

	return levels, nil
}

func readLevel(id string, entry any) (plan.Level, error) {
	if label, ok := entry.(string); ok {
		// Desc stays nil so the wire conversion sends the label, which is what a bare --rate does.
		// Copying the label in would also break the all described or all bare check in validation.
		return plan.Level{Label: label}, nil
	}

	items, ok := mapping(entry)
	if !ok {
		return plan.Level{}, fmt.Errorf(
			"'rate' in question '%s' has a level that is neither a name nor a "+
				"single key mapping", id)
	}

	if len(items) != 1 {
		return plan.Level{}, fmt.Errorf(
			"'rate' in question '%s' has a sequence entry with %d keys, "+
				"each entry names one level", id, len(items))
	}

	label := fmt.Sprintf("%v", items[0].Key)

	desc, err := wireValue(items[0].Value)
	if err != nil {
		return plan.Level{}, fmt.Errorf(
			"'rate' level '%s' in question '%s' cannot be sent: %w", label, id, err)
	}

	return plan.Level{
		Label: label,
		Desc:  desc,
	}, nil
}

func readPolicy(question *plan.Question, fields yaml.MapSlice) error {
	if value, found := lookup(fields, "threshold"); found {
		number, err := readNumber(question.ID, "threshold", value)
		if err != nil {
			return err
		}

		question.Policy.Threshold = &number
	}

	if value, found := lookup(fields, "min_confidence"); found {
		number, err := readNumber(question.ID, "min_confidence", value)
		if err != nil {
			return err
		}

		question.Policy.MinConfidence = &number
	}

	if value, found := lookup(fields, "fallback"); found {
		text, err := readFallback(question.ID, value)
		if err != nil {
			return err
		}

		question.Policy.Fallback = &plan.Fallback{Text: text}

		// Resolved here rather than during validation, so nothing downstream depends on the order
		// the two ran in. Unparseable text is still reported by validation.
		if question.Shape == plan.Noul {
			if parsed, ok := plan.ParseFallback(text); ok {
				question.Policy.Fallback.Boolean = parsed
			}
		}
	}

	return nil
}

func readNumber(id, key string, value any) (float64, error) {
	// goccy yields a bare integer as uint64, a negative one as int64 and anything else as float64.
	// A JSON file yields the json.Number it wrote.
	switch typed := value.(type) {
	case json.Number:
		if number, err := typed.Float64(); err == nil {
			return number, nil
		}
	case float64:
		return typed, nil
	case int64:
		return float64(typed), nil
	case uint64:
		return float64(typed), nil
	}

	return 0, fmt.Errorf(
		"'%s' in question '%s' must be a number, got %s", key, id, describe(value))
}

func readFallback(id string, value any) (string, error) {
	switch typed := value.(type) {
	case string:
		return typed, nil
	case bool:
		// An unquoted 'fallback: true' reaches the loader as a Go bool, while 'fallback: yes'
		// stays a string under the YAML 1.2 core schema.
		return strconv.FormatBool(typed), nil
	default:
		return "", fmt.Errorf(
			"'fallback' in question '%s' must be a string, got %s", id, describe(value))
	}
}

func checkKeys(id string, fields yaml.MapSlice) error {
	known := map[string]struct{}{
		"ask": {}, "yes_means": {}, "no_means": {}, "true": {}, "false": {},
	}

	for _, row := range settingrow.Table() {
		if row.Scope == settingrow.ScopeQuestion && row.FileKey != "" && !row.InBody {
			known[row.FileKey] = struct{}{}
		}
	}

	for _, item := range fields {
		name := fmt.Sprintf("%v", item.Key)
		if _, ok := known[name]; !ok {
			// A silently ignored misspelling leaves the user believing a policy is in force when
			// it is not, and a question file is written once and trusted afterwards.
			return fmt.Errorf("question '%s' has an unknown key '%s'", id, name)
		}
	}

	return nil
}

func oneOf(id string, fields yaml.MapSlice, names ...string) (any, string, bool, error) {
	var (
		value any
		found string
	)

	for _, name := range names {
		got, ok := lookup(fields, name)
		if !ok {
			continue
		}

		if found != "" {
			return nil, "", false, fmt.Errorf("question '%s' has both '%s' and '%s', which name the same description. Keep one",
				id, found, name)
		}

		value, found = got, name
	}

	return value, found, found != "", nil
}
