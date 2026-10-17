package gui

import (
	"encoding/json"
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"testing"
)

func readWeb(t *testing.T, name string) string {
	t.Helper()

	web, err := webFS()
	if err != nil {
		t.Fatal(err)
	}

	data, err := fs.ReadFile(web, name)
	if err != nil {
		t.Fatalf("embedded file %s: %v", name, err)
	}

	return string(data)
}

func loadLocale(t *testing.T, name string) map[string]string {
	t.Helper()

	var messages map[string]string
	if err := json.Unmarshal([]byte(readWeb(t, name)), &messages); err != nil {
		t.Fatalf("%s is not a flat JSON object of strings: %v", name, err)
	}

	return messages
}

func TestLocaleFilesAreValid(t *testing.T) {
	en := loadLocale(t, "locales/en.json")

	if len(en) < 50 {
		t.Fatalf("en.json has only %d entries", len(en))
	}

	for key, text := range en {
		if strings.TrimSpace(text) == "" {
			t.Errorf("en.json: %s is empty", key)
		}

		if !regexp.MustCompile(`^[a-z0-9_]+(\.[a-z0-9_]+)+$`).MatchString(key) {
			t.Errorf("en.json: key %q does not look like namespace.name", key)
		}
	}

	var languages struct {
		Languages []struct{ Code, Name string } `json:"languages"`
	}

	if err := json.Unmarshal([]byte(readWeb(t, "locales/languages.json")), &languages); err != nil {
		t.Fatal(err)
	}

	hasEnglish := false

	for _, lang := range languages.Languages {
		if lang.Code == "" || lang.Name == "" {
			t.Errorf("incomplete language entry %+v", lang)
		}

		if lang.Code == "en" {
			hasEnglish = true
		}

		// every listed language has a valid file that adds no keys English does not have
		messages := loadLocale(t, "locales/"+lang.Code+".json")

		for key := range messages {
			if _, ok := en[key]; !ok {
				t.Errorf("%s.json has key %q that en.json lacks", lang.Code, key)
			}
		}
	}

	if !hasEnglish {
		t.Error("languages.json must list English")
	}
}

var keyLiteral = regexp.MustCompile(`'([a-z0-9_]+\.[a-z0-9_]+)'`)

// keysInScript returns every 'namespace.name' string literal of a script whose namespace exists in en.json
func keysInScript(src string, namespaces map[string]bool) []string {
	var keys []string

	for _, m := range keyLiteral.FindAllStringSubmatch(src, -1) {
		if namespaces[strings.SplitN(m[1], ".", 2)[0]] {
			keys = append(keys, m[1])
		}
	}

	return keys
}

func TestEveryUsedKeyExistsInTheEnglishFile(t *testing.T) {
	en := loadLocale(t, "locales/en.json")

	namespaces := map[string]bool{}
	for key := range en {
		namespaces[strings.SplitN(key, ".", 2)[0]] = true
	}

	used := map[string]string{}

	// data-i18n, data-i18n-title, data-i18n-aria-label, data-i18n-placeholder in the HTML
	attr := regexp.MustCompile(`data-i18n(?:-[a-z-]+)?="([^"]+)"`)
	for _, m := range attr.FindAllStringSubmatch(readWeb(t, "index.html"), -1) {
		used[m[1]] = "index.html"
	}

	// t('...') calls and key tables in the scripts
	for _, script := range []string{"app.js", "i18n.js"} {
		src := readWeb(t, script)

		for _, key := range keysInScript(src, namespaces) {
			used[key] = script
		}

		for _, m := range regexp.MustCompile(`\bt\(\s*'([^']+)'`).FindAllStringSubmatch(src, -1) {
			used[m[1]] = script
		}
	}

	if len(used) < 50 {
		t.Fatalf("found only %d used keys, the extraction is broken", len(used))
	}

	for key, where := range used {
		if _, ok := en[key]; !ok {
			t.Errorf("%s uses %q, which is missing from locales/en.json", where, key)
		}
	}

	// the other way round: no dead texts. errors.* are looked up by the code the server sends
	var unused []string

	for key := range en {
		if _, ok := used[key]; !ok && !strings.HasPrefix(key, "errors.") {
			unused = append(unused, key)
		}
	}

	sort.Strings(unused)

	if len(unused) > 0 {
		t.Errorf("keys in en.json that nothing uses: %v", unused)
	}
}

func TestEveryServerErrorCodeHasAText(t *testing.T) {
	en := loadLocale(t, "locales/en.json")

	for _, code := range AllErrorCodes() {
		if _, ok := en["errors."+code]; !ok {
			t.Errorf("error code %q has no errors.%s in en.json", code, code)
		}
	}

	// the page raises this one itself
	if _, ok := en["errors.network"]; !ok {
		t.Error("errors.network missing")
	}

	// and no text for a code the server never sends
	known := map[string]bool{"network": true}
	for _, code := range AllErrorCodes() {
		known[code] = true
	}

	for key := range en {
		if strings.HasPrefix(key, "errors.") && !known[strings.TrimPrefix(key, "errors.")] {
			t.Errorf("%s is for an error code that does not exist", key)
		}
	}
}

func TestValidationParamsFillTheTextPlaceholders(t *testing.T) {
	en := loadLocale(t, "locales/en.json")
	placeholder := regexp.MustCompile(`\{(\w+)\}`)

	_, problems := Settings{
		SliderMapping: map[string][]string{"x": {"a"}, "1": {" "}, "2": {"a\nb"}, "3": {strings.Repeat("a", 300)}},
		USBIDs:        []string{"nope"},
	}.Validate()

	seen := map[string]bool{}

	for _, p := range problems {
		seen[p.Code] = true

		for _, m := range placeholder.FindAllStringSubmatch(en["errors."+p.Code], -1) {
			if _, ok := p.Params[m[1]]; !ok {
				t.Errorf("errors.%s uses {%s} but the server sends no such parameter (%v)", p.Code, m[1], p.Params)
			}
		}
	}

	for _, code := range []string{CodeUSBIDInvalid, CodeSliderIndexInvalid, CodeTargetEmpty, CodeTargetInvalid, CodeTargetTooLong} {
		if !seen[code] {
			t.Errorf("the test input did not produce %s", code)
		}
	}
}

func TestPageHasNoExternalResources(t *testing.T) {
	forbidden := regexp.MustCompile(`(?i)(https?:)?//[a-z0-9.-]+\.[a-z]{2,}|\bimport\s*\(|<style|\sstyle=|\son[a-z]+=`)

	for _, name := range []string{"index.html", "app.js", "app.css", "i18n.js"} {
		src := readWeb(t, name)

		// the XML namespace and the comment in app.css are no resources
		src = strings.ReplaceAll(src, "http://www.w3.org/2000/svg", "")

		for _, m := range forbidden.FindAllString(src, -1) {
			if name == "app.js" && strings.HasPrefix(m, "<style") {
				continue
			}

			t.Errorf("%s: %q looks like an external resource or inline code, which the CSP forbids", name, m)
		}
	}

	if !strings.Contains(readWeb(t, "index.html"), `<script src="app.js">`) {
		t.Error("index.html does not load app.js")
	}
}

func TestPageUsesInnerHTMLNowhere(t *testing.T) {
	for _, name := range []string{"app.js", "i18n.js"} {
		if src := readWeb(t, name); strings.Contains(src, "innerHTML") || strings.Contains(src, "outerHTML") ||
			strings.Contains(src, "insertAdjacentHTML") || strings.Contains(src, "document.write") || strings.Contains(src, "eval(") {
			t.Errorf("%s inserts markup; process names from the system must only ever be inserted as text", name)
		}
	}
}
