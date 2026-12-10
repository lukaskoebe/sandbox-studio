package agentproto

import "testing"

func TestNearestName(t *testing.T) {
	tools := []string{"tracker_getIssue", "tracker_getIssueComments", "tracker_createIssue", "search", "list_projects"}
	for _, c := range []struct{ name, want string }{
		{"get_issue", "tracker_getIssue"},
		{"tracker-get-issue", "tracker_getIssue"},
		{"create_issue", "tracker_createIssue"},
		{"serach", "search"},
		{"list_project", "list_projects"},
		{"delete_everything", ""},
		{"get", ""},
		{"", ""},
	} {
		if got := NearestName(c.name, tools); got != c.want {
			t.Errorf("%q: %q, want %q", c.name, got, c.want)
		}
	}
}
