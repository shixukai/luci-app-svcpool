package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestParseGoogleCountry(t *testing.T) {
	const label = `<p><a data-name="country-version" role="button">Country version:</a>`
	const end = `</p><h2 id="whats-covered" class="heading">What’s covered</h2>`
	ok := label + " Japan" + end
	for _, tc := range []struct{ in, want string }{
		{ok, "Japan"},
		{label + " New&nbsp;  Zealand " + end, "New Zealand"},
		{label + " Côte d&#8217;Ivoire" + end, "Côte d’Ivoire"},
		{"<script>" + ok + "</script><!--" + ok + "-->" + ok, "Japan"},
		{"<script>" + ok + "</script>", ""},
		{strings.Replace(ok, "Country version:", "Other:", 1), ""},
		{ok + label + " Canada" + end, ""},
		{"Country version: Japan", ""},
		{label + " Japan</p>", ""},
		{label + "<span>Japan</span>" + end, ""},
		{label + " &#60;invalid&#62;" + end, ""},
		{label + "  " + end, ""},
		{label + " Japan\xff" + end, ""},
		{label + " Error 403" + end, ""},
		{"", ""},
	} {
		if got := parseGoogleCountry([]byte(tc.in)); got != tc.want {
			t.Errorf("parseGoogleCountry(%q)=%q, want %q", tc.in, got, tc.want)
		}
	}
	if regionKey("  CÔTE   D’IVOIRE  ") != "côte d'ivoire" {
		t.Error("region key must handle case, whitespace and apostrophes")
	}
}

func testAGFAQ() string {
	var f strings.Builder
	f.WriteString(`<h2 id="other">Before</h2><ul><li>Ignore</li></ul><h2 id="what-is-google-antigravitys-geographical-availability">Availability?</h2>`)
	for i, count := range []int{51, 47, 56, 44, 26} {
		fmt.Fprintf(&f, `<details open><summary>Area %c (%d countries and territories)</summary>`, 'A'+i, count)
		if i == 1 {
			f.WriteString(`<p>Additional <strong>mobile</strong> restrictions</p>`)
		}
		f.WriteString(`<div class="columns-3"><ul>`)
		for j := 0; j < count; j++ {
			switch {
			case i == 0 && j == 0:
				f.WriteString("<li>Côte d&#8217;Ivoire</li>\n")
			case i == 0 && j == 1:
				f.WriteString("<li>New&nbsp;Zealand</li>\n")
			default:
				fmt.Fprintf(&f, "<li>Area %c%c%c</li>\n", 'A'+i, 'A'+j/26, 'A'+j%26)
			}
		}
		f.WriteString("</ul></div></details>\n")
	}
	f.WriteString(`<h2 id="different">After</h2><ul><li>Exclude</li></ul>`)
	return f.String()
}

func TestParseAGAvailability(t *testing.T) {
	complete := testAGFAQ()
	reported := strings.Replace(complete, "(26 countries", "(27 countries", 1)
	for _, b := range []string{complete, reported} {
		got := parseAGAvailability([]byte(b))
		if len(got) != 224 || !got[regionKey("Côte d'Ivoire")] || !got["new zealand"] || got["ignore"] || got["exclude"] {
			t.Errorf("unexpected availability, %d regions", len(got))
		}
	}
	invalid := map[string]string{
		"error":                 "<h2>Service unavailable</h2>",
		"empty":                 "",
		"script":                "<script>" + complete + "</script>",
		"duplicate heading":     complete + complete,
		"missing group":         complete[:strings.Index(complete, "<details")] + complete[strings.Index(complete, "</details>")+len("</details>"):],
		"missing end":           complete[:strings.LastIndex(complete, "<h2")],
		"body truncated":        complete[:len(complete)/2],
		"duplicate group title": strings.Replace(complete, "Area B (", "Area A (", 1),
		"missing row":           strings.Replace(reported, "<li>New&nbsp;Zealand</li>", "", 1),
		"duplicate row":         strings.Replace(reported, "New&nbsp;Zealand", "Côte d'Ivoire", 1),
		"wrong count":           strings.Replace(complete, "(51 countries", "(52 countries", 1),
		"later missing row":     strings.Replace(reported, "<li>Area EAZ</li>", "", 1),
		"unmatched list":        strings.Replace(complete, "</ul></div>", "</div>", 1),
		"outside list":          strings.Replace(complete, "</ul></div>", "</ul><li>Extra</li></div>", 1),
		"non-id":                strings.Replace(complete, `id="what-is-google`, `data-id="what-is-google`, 1),
		"missing tag":           strings.Replace(complete, "Zealand</li>", "Zealand", 1),
		"markup in name":        strings.Replace(complete, "New&nbsp;Zealand", "<b>New Zealand</b>", 1),
		"bad encoding":          strings.Replace(complete, "New&nbsp;Zealand", "New\xffZealand", 1),
	}
	for name, b := range invalid {
		if got := parseAGAvailability([]byte(b)); got != nil {
			t.Errorf("%s accepted with %d regions", name, len(got))
		}
	}
}
