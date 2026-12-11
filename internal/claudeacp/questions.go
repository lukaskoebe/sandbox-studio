package claudeacp

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
)

// askUserQuestion is Claude Code's tool for questions to the user.
const askUserQuestion = "AskUserQuestion"

// askInput is AskUserQuestion's input: one to four questions of two to four options each.
type askInput struct {
	Questions []struct {
		Question    string `json:"question"`
		Header      string `json:"header"`
		MultiSelect bool   `json:"multiSelect"`
		Options     []struct {
			Label       string `json:"label"`
			Description string `json:"description"`
		} `json:"options"`
	} `json:"questions"`
}

// plainText is what a refused question tells Claude to do instead.
const plainText = " Ask in plain text in your reply and wait for the user's answer."

// askQuestions asks Studio's user AskUserQuestion's questions as a form, one field of labelled
// options per question, and allows the tool with the answers: the input as it came, plus
// answers, which maps each question's text to the label chosen, or the labels joined with
// ", " for a question that takes several. Declined, cancelled or not askable, the tool is
// denied with a message that says so.
func (s *session) askQuestions(input json.RawMessage) permissionAnswer {
	var in askInput
	if err := json.Unmarshal(input, &in); err != nil || len(in.Questions) == 0 {
		return denied("The question had no questions Studio could show." + plainText)
	}
	req, names := elicitation(s.id, in)
	raw, err := s.a.call(s.a.ctx, acp.MethodElicitationCreate, req)
	if err != nil {
		return denied("Studio couldn't show the question: " + err.Error() + "." + plainText)
	}
	var res acp.ElicitationResponse
	if err := json.Unmarshal(raw, &res); err != nil {
		return denied("Studio's answer was not valid." + plainText)
	}
	switch res.Action {
	case acp.ElicitAccept:
	case acp.ElicitDecline:
		return denied("The user skipped the question in Studio. Go on with your best judgment, or ask in plain text if you can't.")
	default:
		return denied("The user didn't answer the question in Studio, or Studio couldn't show it." + plainText)
	}
	var content map[string]any
	if err := json.Unmarshal(res.Content, &content); err != nil {
		return denied("Studio's answer was not valid." + plainText)
	}
	answers := map[string]string{}
	for i, q := range in.Questions {
		var picked []string
		switch v := content[names[i]].(type) {
		case string:
			picked = append(picked, v)
		case []any:
			for _, l := range v {
				picked = append(picked, fmt.Sprint(l))
			}
		}
		// The user's own answer stands for the choice of one, and joins the choices of several.
		if other, _ := content[names[i]+otherSuffix].(string); strings.TrimSpace(other) != "" {
			if !q.MultiSelect {
				picked = nil
			}
			picked = append(picked, strings.TrimSpace(other))
		}
		if len(picked) > 0 {
			answers[q.Question] = strings.Join(picked, ", ")
		}
	}
	if len(answers) == 0 {
		return denied("The user sent no answer in Studio. Go on with your best judgment, or ask in plain text if you can't.")
	}
	var updated map[string]json.RawMessage
	if err := json.Unmarshal(input, &updated); err != nil || updated == nil {
		return denied("The question's input was not an object." + plainText)
	}
	updated["answers"], _ = json.Marshal(answers)
	b, err := json.Marshal(updated)
	if err != nil {
		return denied("The answers could not be written." + plainText)
	}
	return permissionAnswer{Behavior: "allow", UpdatedInput: b}
}

// otherSuffix names the field beside a question's options where the user types an answer of
// their own, as Claude Code's own prompt offers "Other".
const otherSuffix = "_other"

// elicitation is the form that asks in's questions, and the field of each. A question picks
// one of its options' labels (oneOf), or several (anyOf), each option titled with its label
// and described by its description; a text field after it takes an answer of the user's own,
// so neither is required (OpenCode's ACP layer asks its questions the same way).
func elicitation(session string, in askInput) (acp.ElicitationRequest, []string) {
	props := map[string]any{}
	var names, headers []string
	for i, q := range in.Questions {
		name := fmt.Sprintf("q%d", i+1)
		names = append(names, name)
		options := make([]map[string]any, 0, len(q.Options))
		for _, o := range q.Options {
			opt := map[string]any{"const": o.Label, "title": o.Label}
			if o.Description != "" {
				opt["description"] = o.Description
			}
			options = append(options, opt)
		}
		title := q.Question
		if title == "" {
			title = q.Header
		}
		field := map[string]any{"type": "string", "title": title, "oneOf": options}
		if q.MultiSelect {
			field = map[string]any{"type": "array", "title": title, "items": map[string]any{"anyOf": options}, "minItems": 1, "uniqueItems": true}
		}
		if len(options) == 0 {
			field = map[string]any{"type": "string", "title": title}
		} else {
			props[name+otherSuffix] = map[string]any{"type": "string", "title": title + " (other)", "description": "Type your own answer", "maxLength": 2000}
		}
		props[name] = field
		if h := strings.TrimSpace(q.Header); h != "" {
			headers = append(headers, h)
		}
	}
	message := strings.Join(headers, " · ")
	switch {
	case message != "":
	case len(in.Questions) == 1:
		message = "A question to answer"
	default:
		message = fmt.Sprintf("%d questions to answer", len(in.Questions))
	}
	schema, _ := json.Marshal(map[string]any{"type": "object", "properties": props})
	return acp.ElicitationRequest{SessionID: session, Mode: "form", Message: message, RequestedSchema: schema}, names
}
