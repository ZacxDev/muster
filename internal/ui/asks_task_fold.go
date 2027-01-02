package ui

import "strconv"

// asksTaskFoldAttr marks the feed's fold of older task cards (asks_card.go's script keeps
// it open across a live refresh).
const asksTaskFoldAttr = "data-asks-task-fold"

// AsksTaskFoldHTML is the feed's <li> holding n more task cards (cards, their <li>s)
// behind one line, closed: many tasks waiting at once never bury the rest of the feed.
func AsksTaskFoldHTML(n int, cards string) string {
	words := strconv.Itoa(n) + " more tasks need you"
	if n == 1 {
		words = "1 more task needs you"
	}
	return `<li class="col-span-full"><details class="` + AsksDetailsClass + `" ` + asksTaskFoldAttr + `><summary class="` + AskPageReadMoreSummaryClass + `">` + words +
		`</summary><ul class="` + AsksFeedGridClass + `">` + cards + `</ul></details></li>` + "\n"
}
