package agentproto

import (
	"strings"
	"unicode"
)

// NearestName picks the one of names an unknown name most likely meant, for an error that says
// "did you mean": the same name written another way (get-issue, getIssue), a name that holds
// it or that it holds (get_issue for tracker_getIssue), or one a typo away. Empty when nothing
// is close, so an error never points at a tool the caller didn't mean. It only ever words an
// error: nothing is called under a name the caller didn't give.
func NearestName(name string, names []string) string {
	want := plainName(name)
	if want == "" {
		return ""
	}
	best, bestScore := "", 0
	for _, n := range names {
		have := plainName(n)
		score := 0
		switch {
		case have == "":
		case have == want:
			score = 1000
		case len(want) >= 4 && (strings.Contains(have, want) || strings.Contains(want, have) && len(have) >= 4):
			// The closer in length, the likelier: get_issue is nearer to x_getIssue than to
			// x_getIssueComments.
			score = 500 - abs(len(have)-len(want))
		default:
			// Two edits cover swapped letters; a short name gets one.
			limit := 1
			if len(want) >= 5 {
				limit = max(2, len(want)/4)
			}
			if d := editDistance(want, have); d <= limit {
				score = 100 - d
			}
		}
		if score > bestScore {
			best, bestScore = n, score
		}
	}
	return best
}

// plainName is a name in lower case without its separators.
func plainName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// editDistance is the Levenshtein distance between a and b.
func editDistance(a, b string) int {
	ar, br := []rune(a), []rune(b)
	prev := make([]int, len(br)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		cur := make([]int, len(br)+1)
		cur[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(br)]
}
