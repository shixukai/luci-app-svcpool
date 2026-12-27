package main

import (
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	googleHidden       = regexp.MustCompile(`(?is)<!--.*?(?:-->|\z)|<script\b[^>]*>.*?(?:</script\s*>|\z)|<style\b[^>]*>.*?(?:</style\s*>|\z)`)
	googleCountryLabel = regexp.MustCompile(`(?i)<a(?:\s[^>]*)?\srole\s*=\s*["']button["'][^>]*>\s*Country\s+version:\s*</a>`)
	googleCountryValue = regexp.MustCompile(`(?i)^([^<>]{1,128})</p>\s*<h2(?:\s[^>]*)?\sid\s*=\s*["']whats-covered["'][^>]*>`)
	regionName         = regexp.MustCompile(`^[\p{L}][\p{L}\p{M} .,'’()&-]{0,99}$`)
	agHeading          = regexp.MustCompile(`(?i)<h2(?:\s[^>]*)?\sid\s*=\s*["']what-is-google-antigravitys-geographical-availability["'][^>]*>[^<]*</h2>`)
	agNextHeading      = regexp.MustCompile(`(?i)<h2(?:\s[^>]*)?>`)
	agGroup            = regexp.MustCompile(`(?is)<details(?:\s[^>]*)?>\s*<summary>\s*([^<()]+)\(([0-9]{1,3}) countries and territories\)\s*</summary>(.*?)</details>`)
	agItems            = regexp.MustCompile(`(?is)<ul>\s*((?:<li>[^<>]{1,128}</li>\s*)+)</ul>`)
	agItem             = regexp.MustCompile(`(?i)<li>([^<>]+)</li>`)
)

// Normalize typography without guessing geographic aliases or dropping qualifiers.
func regionKey(s string) string {
	return strings.ToLower(strings.ReplaceAll(strings.Join(strings.Fields(s), " "), "’", "'"))
}

func googleRegionText(s string) string {
	s = strings.Join(strings.Fields(html.UnescapeString(s)), " ")
	if !regionName.MatchString(s) {
		return ""
	}
	return s
}

// The terms page gives an unauthenticated hint, not an account eligibility check.
func parseGoogleCountry(b []byte) string {
	if !utf8.Valid(b) {
		return ""
	}
	page := googleHidden.ReplaceAllString(string(b), "")
	labels := googleCountryLabel.FindAllStringIndex(page, 2)
	if len(labels) != 1 {
		return ""
	}
	value := googleCountryValue.FindStringSubmatch(page[labels[0][1]:])
	if value == nil {
		return ""
	}
	return googleRegionText(value[1])
}

// Reject partial lists. Never let a missing section turn every route negative.
func parseAGAvailability(b []byte) map[string]bool {
	if !utf8.Valid(b) {
		return nil
	}
	page := googleHidden.ReplaceAllString(string(b), "")
	headers := agHeading.FindAllStringIndex(page, 2)
	if len(headers) != 1 {
		return nil
	}
	section := page[headers[0][1]:]
	end := agNextHeading.FindStringIndex(section)
	if end == nil {
		return nil
	}
	section = section[:end[0]]
	const groupCount = 5
	groups := agGroup.FindAllStringSubmatch(section, groupCount+1)
	if len(groups) != groupCount {
		return nil
	}
	lower := strings.ToLower(section)
	for _, tag := range []string{"<details", "</details>", "<summary>", "</summary>", "<ul>", "</ul>"} {
		if strings.Count(lower, tag) != groupCount {
			return nil
		}
	}
	names, result := map[string]bool{}, map[string]bool{}
	for i, group := range groups {
		title := regionKey(googleRegionText(group[1]))
		if title == "" || names[title] {
			return nil
		}
		names[title] = true
		list := agItems.FindStringSubmatch(group[3])
		if list == nil {
			return nil
		}
		rows := agItem.FindAllStringSubmatch(list[1], -1)
		expected, _ := strconv.Atoi(group[2])
		// The final published summary currently reports 27 for 26 complete rows.
		// Accept the corrected count too, without inventing a missing entry.
		if len(rows) != expected && !(i == groupCount-1 && expected == 27 && len(rows) == 26) {
			return nil
		}
		for _, row := range rows {
			key := regionKey(googleRegionText(row[1]))
			if key == "" || result[key] {
				return nil
			}
			result[key] = true
		}
	}
	if strings.Count(lower, "<li>") != len(result) || strings.Count(lower, "</li>") != len(result) {
		return nil
	}
	return result
}
