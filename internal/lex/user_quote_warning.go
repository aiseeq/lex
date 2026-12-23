package lex

import (
	"regexp"
	"unicode/utf8"
)

var datedUserReference = regexp.MustCompile(`(?:пользователь (?:[0-9]{2}\.[0-9]{2}|[0-9]{4}-[0-9]{2}-[0-9]{2})|(?:слова|уточнение|ответ|реплика|решение|срок|шаблон|выбор|заказ) пользователя\s*\(?\s*(?:[0-9]{2}\.[0-9]{2}|[0-9]{4}-[0-9]{2}-[0-9]{2}))`)
var userMention = regexp.MustCompile(`(?:пользователь|пользователя|пользователю|пользователи|пользователей|пользователям|пользователях|пользователями)(?:[^а-яё]|$)`)
var userReferenceDate = regexp.MustCompile(`[0-9]{2}\.[0-9]{2}|[0-9]{4}-[0-9]{2}-[0-9]{2}`)
var openingQuote = regexp.MustCompile(`«`)
var undatedColleagueQuote = regexp.MustCompile(`пользователь\s+(?:ей|ему)\s*:\s*«`)
var unquotedWordPointer = regexp.MustCompile(`слово пользователя`)

func hasUserQuoteInText(body []byte) bool {
	text := string(body)
	return datedUserReference.MatchString(text) || (hasDatedUserQuote(text) && !unquotedWordPointer.MatchString(text)) || undatedColleagueQuote.MatchString(text)
}

func hasDatedUserQuote(text string) bool {
	users := userMention.FindAllStringIndex(text, -1)
	dates := userReferenceDate.FindAllStringIndex(text, -1)
	quotes := openingQuote.FindAllStringIndex(text, -1)
	for _, user := range users {
		for _, date := range dates {
			if user[0] > date[0] || utf8.RuneCountInString(text[user[0]:date[0]]) > 110 {
				continue
			}
			for _, quote := range quotes {
				if quote[0] >= date[0] && utf8.RuneCountInString(text[user[0]:quote[0]]) <= 110 {
					return true
				}
			}
		}
	}
	return false
}
