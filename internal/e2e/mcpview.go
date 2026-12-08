//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/lukaskoebe/sandbox-studio/internal/agentmem"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// ViewModel is the e2e Studio's utility model for the sentences of MCP calls' cards
// (internal/mcp/views.go): it makes no connection, and answers by the tool's name, for the
// tools of the fake chat server (mcp.go). Any other tool gets no view, so the cards of the
// other specs keep their forms.
func ViewModel(store.Provider, string) (agentmem.LLM, agentmem.UtilityModel, error) {
	return viewModel{}, agentmem.UtilityModel{Kind: "e2e", Model: "e2e-viewer", PriceInPerM: 1, PriceOutPerM: 5, Priced: true}, nil
}

type viewModel struct{}

// viewAnswers are the fake's answers by tool: a good view, one that names an argument the tool
// hasn't got (refused), and one with markup, which the card shows as text.
var viewAnswers = map[string]string{
	"send_message": `{"sentence":"Send a message to {chat_jid}: {message}","fields":{"chat_jid":{"label":"Chat","format":"phone"},` +
		`"message":{"label":"Message","format":"message"},"reply_to_message_id":{"label":"Reply to","technical":true}}}`,
	"rename_label": `{"sentence":"Rename the label {label_id} to {colour}"}`,
	"post_note":    "```json\n" + `{"sentence":"Post <b>{text}</b> as **{author}**","fields":{"text":{"label":"<i>Note</i>","format":"message"}}}` + "\n```",
}

func (viewModel) Complete(_ context.Context, r agentmem.Request) (agentmem.Response, error) {
	body, ok := between(r.User, "<tool>\n", "\n</tool>")
	if !ok {
		return agentmem.Response{}, fmt.Errorf("e2e view model: no tool")
	}
	var tool struct{ Name string }
	if err := json.Unmarshal([]byte(body), &tool); err != nil {
		return agentmem.Response{}, err
	}
	answer, ok := viewAnswers[tool.Name]
	if !ok {
		return agentmem.Response{}, fmt.Errorf("e2e view model: no view for %s", tool.Name)
	}
	return agentmem.Response{Text: answer, InputTokens: 400, OutputTokens: 60}, nil
}
