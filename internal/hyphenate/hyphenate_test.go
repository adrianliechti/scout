package hyphenate

import (
	"strings"
	"testing"
)

// split breaks a word as lines of no width do: at its first point, and what
// is left as a word of its own.
func split(d *Dict, word string, l Limits) string {
	var sb strings.Builder
	for {
		p := d.Points(nil, word, l)
		if len(p) == 0 {
			sb.WriteString(word)
			return sb.String()
		}
		sb.WriteString(word[:p[0]] + "|")
		word = word[p[0]:]
	}
}

// TestAsChrome compares words with where Chrome 159 breaks them.
func TestAsChrome(t *testing.T) {
	for lang, words := range map[string]string{
		"de":    "over|dres|sed be|reit|zu|stel|len sul|ta|nine ga|ra|gen Sin|nen|tau|mel hel|le|nisch An|äs|the|tika gra|nu|lär plantsch|be|cken be|we|gungs|un|fä|hig mä|ßig|keit wei|ter|tra|gen an|zu|hal|ten un|ter|wer|fen",
		"en":    "ab|sen|teeism dis|so|nance re|stric|tive|ness os|mo|sis em|place|ment non|con|trib|utory grub|bi|ness be|hav|ior games|man|ship car|ica|tur|ist un|mar|ried non|ad|hes|ive pri|va|ti|za|tion co|in|cide",
		"en-GB": "al|co|holic be|go|nia tuber|cu|lous hu|mor|ous|ness col|on|ize pu|gil|istic re|po|si|tion con|vert|ible pu|eril|ity de|pos|it|ory wist|ful|ness mi|cro|loan em|bel|lish at|tri|bu|tion",
		"fr":    "vac|ci|noïde dé|cen|tre|ment so|ma|ti|ser bio|thé|ra|pie per|sé|cu|teur po|ly|vi|ta|mine re|van|chard ro|ma|rin pa|lo|ter tri|cho|mo|nase ada|man|tin bio|lo|gi|que|ment déso|béis|sance hy|dra|table",
		"es":    "in|cen|dio in|gre|sar len|gua|deta fla|gran|cia cha|fa|rote en|la|tar em|pur|pu|rado ha|lo|que in|he|rente in|va|riante re|cha|za|dor su|pe|ra|bun|dar pro|va|gar des|ca|cha|rrar",
		"it":    "Tre|si|gallo me|no|ma|zione os|si|fero ab|bel|li|mento ri|ca|pi|tando Se|me|stene do|si|me|tria vul|ca|no|loga oro|lo|gio acro|ba|tica mi|cro|niz|zare di|met|tendo sta|ti|sta au|ten|ti|fi|care",
		"pt":    "vi|to|ri|anismo ova|li|za|ção des|mo|grá|fico con|dro|coco ate|ro|ma|sia ta|la|mo|es|tri|ado er|go|tismo agri|men|sar le|ca|nií|deo es|ca|dó|rio mi|xo|lím|nio gas|tro|di|afa|nia po|le|mís|tico ras|ca|deira",
		"nl":    "Si|ci|li|aanse ver|zoe|nings|ge|zind sym|bo|lis|tisch op|scha|ling ge|tor|teld om|ver|lo|pen ko|nin|gin|nen|acht sub|tro|pen toe|zichts|in|stan|tie trap|lo|per ie|der|eens ener|gie|hef|fing te|gen|ze|gel wo|ning|bouw|ver|eni|ging",
		"nb":    "lags|styre|med|lem|met for|svar|sstra|te|gi|ene freds|po|li|tik|ker grunn|boks|hei|mel strøm|nings|rate Ne|ver|dal im|port|sys|tem kreft|kam|pene for|skus|ling hen|le|ding Stok|mark|nes pro|gram|vare|le|ve|ran|dør av|be|nyt|tel|sene hjerte|li|delse",
		"nn":    "eve|ne|menti pa|les|tina|kon|flikt yt|ter|tøy un|der|vis|nings|boki fram|halds|kur|sus and|un|gar mor|gon|kon|sert la|ger|re|surs fah|ren|heitska|læn jus|ter|stelli veksle|pen|gar un|der|skål ti|tals|sys|temi tryg|gings|spørs|mål",
		"uk":    "со|юзни|чок ма|со|обмін за|ма|яку|вати фон|до|за|без|пе|че|ний одно|па|чко|вий що|якнай|вжи|ва|ні|ший вшну|ро|ву|ва|тися оплом|бу|ва|ння зне|ва|ди|тися си|ро|тонька Но|во|тни за|хре|стити ку|та|тися по|пе|ре|жи|вати",
		"et":    "van|du|ma|tu|tagi õr|nu|ta|ma|tu|tagi pro|tekt|sio|nism kor|re|lat|sioo|niga lah|na|sid si|nen|dusi käs|nu|tus|tesse bas|kakki|sid võ|be|lesi|megi aeg|le|vu|sega õpi|las|konda avi|ta|mi|noo|siga ja|nu|tuist sõ|ra|keste",
		"de-CH": "bei|spiels|weise kei|nes|wegs Schwin|ge|rad|ap|ter auf|schnei|den ab|neh|mer kur|sor|tas|ten of|fen|bach Ge|rad|li|nig|keit ur|groß|el|tern ver|heim|li|chen zu|sam|men|ge|flos|sen bar|geld|los El|lip|sen|glei|chung kar|wo|che",
	} {
		d := For(lang)
		if d == nil {
			t.Fatalf("no dictionary for %s", lang)
		}
		for want := range strings.FieldsSeq(words) {
			if got := split(d, strings.ReplaceAll(want, "|", ""), Default); got != want {
				t.Errorf("%s: %s, want %s", lang, got, want)
			}
		}
	}
}

func TestPoints(t *testing.T) {
	for _, c := range []struct {
		lang, word string
		limits     Limits
		want       string // with all points
	}{
		{"de", "Lebensversicherung", Default, "Le|bens|ver|si|che|rung"},
		{"de", "Lebensversicherung", Limits{18, 3, 5}, "Lebens|ver|si|cherung"},
		{"de", "Lebensversicherung", Limits{19, 2, 3}, "Lebensversicherung"},
		{"de", "»(Mainstream)«:", Default, "»(Main|stream)«:"},
		{"de", "MAINSTREAM", Default, "MAIN|STREAM"},
		{"de", "2023jahrgang", Default, "2023jahrgang"},
		{"de", "aber", Default, "aber"},
		{"de", "", Default, ""},
		{"de", strings.Repeat("Donau", 13), Default, strings.Repeat("Donau", 13)}, // too long
		{"en", "associate", Default, "as|so|ciate"},                               // an exception to the patterns
		{"en", "Hyphenation", Default, "Hyphenation"},                             // may be a name
		{"en", "hyphenation", Default, "hy|phen|ation"},
		{"en-IE", "associate", Default, "as|so|ci|ate"},
		{"EN-us-x-y", "hyphenation", Default, "hy|phen|ation"},
		{"fr", "l’administration", Default, "l’ad|mi|nis|tra|tion"},
	} {
		got, last := "", 0
		for _, p := range For(c.lang).Points(nil, c.word, c.limits) {
			got, last = got+c.word[last:p]+"|", p
		}
		if got += c.word[last:]; got != c.want {
			t.Errorf("%s %s %v: %s, want %s", c.lang, c.word, c.limits, got, c.want)
		}
	}
	for _, lang := range []string{"", "pl", "x-de", "deu", "-"} {
		if For(lang) != nil {
			t.Errorf("a dictionary for %q", lang)
		}
	}
}

func BenchmarkPoints(b *testing.B) {
	d := For("de")
	var buf [16]int
	b.ReportAllocs()
	for b.Loop() {
		d.Points(buf[:0], "Lebensversicherungsgesellschaft", Default)
	}
}

func BenchmarkRead(b *testing.B) {
	for b.Loop() {
		(&Dict{files: german.files}).read()
	}
}
