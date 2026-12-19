package jara

import "strings"

// chatFuzzyScore scores how well query matches name as a subsequence of its
// letters, ignoring case; 0 means it does not match. A prefix scores
// highest, then a run of letters inside the name, then letters at word
// starts and in a row, so "/re" ranks /resume above /approve.
func chatFuzzyScore(name, query string) int {
	name, query = strings.ToLower(name), strings.ToLower(query)
	if query == "" {
		return 1
	}
	if strings.HasPrefix(name, query) {
		return 100000 - len(name)
	}
	score, next, previous := 0, 0, -2
	for index := 0; index < len(query); index++ {
		found := strings.IndexByte(name[next:], query[index])
		if found < 0 {
			return 0
		}
		found += next
		score++
		if found == previous+1 {
			score += 4 // letters in a row
		}
		if found == 0 || strings.IndexByte(" /-_.@", name[found-1]) >= 0 {
			score += 8 // the start of a word
		}
		previous, next = found, found+1
	}
	if strings.Contains(name, query) {
		score += 1000
	}
	return 100 + score
}
