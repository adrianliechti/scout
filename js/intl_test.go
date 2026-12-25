package js

import (
	"strings"
	"testing"
	"time"
)

// Intl as Chrome 158 formats it: the expectations are Chrome's for the
// same expressions (default locale en-US, time zone UTC). They are a
// sample of a larger comparison of scout with Chromium over many
// locales, options and values (see js/internal/intl).

func TestIntlChrome(t *testing.T) {
	r := New()
	r.SetTimeZone(time.UTC)
	r.SetLocale("en-US")
	for _, c := range []struct{ src, want string }{
		// nf
		{`new Intl.NumberFormat("en-US").format(1234567.891)`,
			"1,234,567.891"},
		{`[0, -0, 1, 0.05, 1.25, 2.5, -2.5, 15, 1234.5678, -98765.4321, 1e-7].map(n => new Intl.NumberFormat("en-US", {"useGrouping":false}).format(n)).join('|')`,
			"0|-0|1|0.05|1.25|2.5|-2.5|15|1234.568|-98765.432|0"},
		{`new Intl.NumberFormat("ko", {style:'currency', currency:"INR"}).format(-1234.5)`,
			"-₹1,234.50"},
		{`[12,2,1999.995,42624.94,-38703].map(n => new Intl.NumberFormat("vi", {"notation":"engineering"}).format(n)).join('|')`,
			"12E0|2E0|2E3|42,625E3|-38,703E3"},
		{`[1, 2.5, 1234].map(n => new Intl.NumberFormat("id", {style:'unit', unit:"kilometer-per-hour", unitDisplay:"short"}).format(n)).join('|')`,
			"1 km/j|2,5 km/j|1.234 km/j"},
		{`new Intl.NumberFormat("fr-FR").format(-0.5)`,
			"-0,5"},
		{`new Intl.NumberFormat("es-MX", {style:'currency', currency:"CHF"}).format(-1234.5)`,
			"-CHF\u00a01,234.50"},
		{`new Intl.NumberFormat("ar-EG").format('1234567890123456789012.5') + '|' + new Intl.NumberFormat("ar-EG").format(12345678901234567890n)`,
			"١٬٢٣٤٬٥٦٧٬٨٩٠٬١٢٣٬٤٥٦٬٧٨٩٬٠١٢٫٥|١٢٬٣٤٥٬٦٧٨٬٩٠١٬٢٣٤٬٥٦٧٬٨٩٠"},
		{`[1,1999.995,12,40071.5,-20180].map(n => new Intl.NumberFormat("sv", {"style":"percent","maximumFractionDigits":1}).format(n)).join('|')`,
			"100\u00a0%|199\u00a0999,5\u00a0%|1\u00a0200\u00a0%|4\u00a0007\u00a0150\u00a0%|\u22122\u00a0018\u00a0000\u00a0%"},
		{`[1, 2.5, 1234].map(n => new Intl.NumberFormat("tr", {style:'unit', unit:"celsius", unitDisplay:"narrow"}).format(n)).join('|')`,
			"1°C|2,5 °C|1.234 °C"},
		{`[1, 2.5, 1234].map(n => new Intl.NumberFormat("en-US", {style:'unit', unit:"hour", unitDisplay:"long"}).format(n)).join('|')`,
			"1 hour|2.5 hours|1,234 hours"},
		{`[1, 2.5, 1234].map(n => new Intl.NumberFormat("el", {style:'unit', unit:"percent", unitDisplay:"short"}).format(n)).join('|')`,
			"1%|2,5%|1.234%"},
		{`[2,12,0.000123,9452.4,-61825].map(n => new Intl.NumberFormat("en-IN", {"style":"currency","currency":"SEK","currencyDisplay":"symbol","currencySign":"accounting"}).format(n)).join('|')`,
			"SEK\u00a02.00|SEK\u00a012.00|SEK\u00a00.00|SEK\u00a09,452.40|(SEK\u00a061,825.00)"},
		{`[1234, 15300, 999999, 1250000, 3e9, -7.5e12].map(n => new Intl.NumberFormat("cs", {notation:'compact'}).format(n)).join('|')`,
			"1,2\u00a0tis.|15\u00a0tis.|1\u00a0mil.|1,3\u00a0mil.|3\u00a0mld.|-7,5\u00a0bil."},
		{`new Intl.NumberFormat("de-DE", {style:'currency', currency:'USD', currencyDisplay:'narrowSymbol'}).format(1234.5)`,
			"1.234,50\u00a0$"},
		{`new Intl.NumberFormat("ar", {style:'currency', currency:"USD"}).format(-1234.5)`,
			"\u200f\u200e-1,234.50\u00a0US$"},
		{`[101,7.5,12,9920.01,-21913].map(n => new Intl.NumberFormat("fi", {"style":"percent","maximumFractionDigits":2}).format(n)).join('|')`,
			"10\u00a0100\u00a0%|750\u00a0%|1\u00a0200\u00a0%|992\u00a0001\u00a0%|\u22122\u00a0191\u00a0300\u00a0%"},
		{`[0, -0, 1, 0.05, 1.25, 2.5, -2.5, 15, 1234.5678, -98765.4321, 1e-7].map(n => new Intl.NumberFormat("ar-EG", {"notation":"compact","maximumFractionDigits":2}).format(n)).join('|')`,
			"٠|\u061c-٠|١|٠٫٠٥|١٫٢٥|٢٫٥|\u061c-٢٫٥|١٥|١٫٢٣\u00a0ألف|\u061c-٩٨٫٧٧\u00a0ألف|٠"},
		{`[1, 2.5, 1234].map(n => new Intl.NumberFormat("sv", {style:'unit', unit:"second", unitDisplay:"short"}).format(n)).join('|')`,
			"1 s|2,5 s|1\u00a0234 s"},
		{`new Intl.NumberFormat("it-IT").format(-0.5)`,
			"-0,5"},
		{`[0,0,1,-1,1.5,2,3,5,11,21,0.5,0.123456,1234.5,-1234.5678,12345678,1234567.891,0.000001234,1e+21,123456789012,NaN,Infinity,-Infinity,999.999,1000,1e-7].map(n => new Intl.NumberFormat("da").format(n)).join('|')`,
			"0|0|1|-1|1,5|2|3|5|11|21|0,5|0,123|1.234,5|-1.234,568|12.345.678|1.234.567,891|0|1.000.000.000.000.000.000.000|123.456.789.012|NaN|∞|-∞|999,999|1.000|0"},
		{`[2500000000,-0.01,12,59535.68,-30705].map(n => new Intl.NumberFormat("sv", {"notation":"scientific"}).format(n)).join('|')`,
			"2,5×10^9|\u22121×10^\u22122|1,2×10^1|5,954×10^4|\u22123,071×10^4"},
		{`[1234, 15300, 999999, 1250000, 3e9, -7.5e12].map(n => new Intl.NumberFormat("ro", {notation:'compact'}).format(n)).join('|')`,
			"1,2\u00a0K|15\u00a0K|1\u00a0mil.|1,3\u00a0mil.|3\u00a0mld.|-7,5\u00a0tril."},
		{`[1234, 15300, 1250000, 3e9].map(n => new Intl.NumberFormat("cs", {notation:'compact', compactDisplay:'long'}).format(n)).join('|')`,
			"1,2 tisíce|15 tisíc|1,3 milionu|3 miliardy"},
		{`new Intl.NumberFormat("ja").format(-0.5)`,
			"-0.5"},
		{`[1, 2.5, 1234].map(n => new Intl.NumberFormat("fi", {style:'unit', unit:"kilometer-per-hour", unitDisplay:"short"}).format(n)).join('|')`,
			"1 km/h|2,5 km/h|1\u00a0234 km/h"},
		{`JSON.stringify(new Intl.NumberFormat("it-IT", {style:'currency', currency:'EUR'}).formatToParts(-1234.56))`,
			"[{\"type\":\"minusSign\",\"value\":\"-\"},{\"type\":\"integer\",\"value\":\"1234\"},{\"type\":\"decimal\",\"value\":\",\"},{\"type\":\"fraction\",\"value\":\"56\"},{\"type\":\"literal\",\"value\":\"\u00a0\"},{\"type\":\"currency\",\"value\":\"€\"}]"},
		{`new Intl.NumberFormat("fa", {style:'percent'}).format(0.256)`,
			"۲۶٪"},
		{`new Intl.NumberFormat("pt-BR", {signDisplay:'always'}).format(5) + '|' + new Intl.NumberFormat("pt-BR", {signDisplay:'exceptZero'}).format(0)`,
			"+5|0"},
		{`new Intl.NumberFormat("cs").format(-0.5)`,
			"-0,5"},
		{`[31415.926535,2500000000,101,63436.64,-68970].map(n => new Intl.NumberFormat("ar", {}).format(n)).join('|')`,
			"31,415.927|2,500,000,000|101|63,436.64|\u200e-68,970"},
		{`[-0.01,1000000,-3,27222.97,-50494].map(n => new Intl.NumberFormat("he", {"style":"unit","unit":"liter-per-kilometer","unitDisplay":"long"}).format(n)).join('|')`,
			"\u200e-0.01 ליטר/קילומטר|1,000,000 ליטרים/קילומטר|\u200e-3 ליטרים/קילומטר|27,222.97 ליטרים/קילומטר|\u200e-50,494 ליטרים/קילומטר"},
		{`[1234, 15300, 999999, 1250000, 3e9, -7.5e12].map(n => new Intl.NumberFormat("es-MX", {notation:'compact'}).format(n)).join('|')`,
			"1.2\u00a0k|15\u00a0k|1\u00a0M|1.3\u00a0M|3000\u00a0M|-7.5\u00a0B"},
		{`[1, 2.5, 1234].map(n => new Intl.NumberFormat("nb", {style:'unit', unit:"liter", unitDisplay:"long"}).format(n)).join('|')`,
			"1 liter|2,5 liter|1\u00a0234 liter"},
		{`[-45678.9,0.25,1,10397.4,-10739].map(n => new Intl.NumberFormat("ja", {"notation":"compact","compactDisplay":"long","style":"currency","currency":"CHF"}).format(n)).join('|')`,
			"-CHF\u00a04.6万|CHF\u00a00.25|CHF\u00a01|CHF\u00a01万|-CHF\u00a01.1万"},
		{`[1, 2.5, 1234].map(n => new Intl.NumberFormat("ar", {style:'unit', unit:"liter", unitDisplay:"long"}).format(n)).join('|')`,
			"لتر|2.5 لتر|1,234 لتر"},
		{`[1, 2.5, 1234].map(n => new Intl.NumberFormat("da", {style:'unit', unit:"hour", unitDisplay:"long"}).format(n)).join('|')`,
			"1 time|2,5 timer|1.234 timer"},
		{`[1, 2.5, 1234].map(n => new Intl.NumberFormat("pt-BR", {style:'unit', unit:"percent", unitDisplay:"short"}).format(n)).join('|')`,
			"1%|2,5%|1.234%"},
		{`[1234, 15300, 999999, 1250000, 3e9, -7.5e12].map(n => new Intl.NumberFormat("uk", {notation:'compact'}).format(n)).join('|')`,
			"1,2\u00a0тис.|15\u00a0тис.|1\u00a0млн|1,3\u00a0млн|3\u00a0млрд|-7,5\u00a0трлн"},
		{`new Intl.NumberFormat("nl").formatRange(3, 5) + '|' + new Intl.NumberFormat("nl", {style:'currency', currency:'EUR'}).formatRange(3, 5)`,
			"3-5|€\u00a03,00-5,00"},
		{`new Intl.NumberFormat("en-GB", {style:'currency', currency:"EUR"}).format(-1234.5)`,
			"-€1,234.50"},
		{`[1, 2.5, 1234].map(n => new Intl.NumberFormat("zh-HK", {style:'unit', unit:"liter", unitDisplay:"long"}).format(n)).join('|')`,
			"1 公升|2.5 公升|1,234 公升"},
		{`(1234.5).toLocaleString("fr-FR") + '|' + (12345n).toLocaleString("fr-FR")`,
			"1\u202f234,5|12\u202f345"},
		{`[123456, 0.00012].map(n => new Intl.NumberFormat("it-IT", {notation:'engineering'}).format(n)).join('|')`,
			"123,456E3|120E-6"},
		{`[-0.01,-3,-3,49543.67,-39431].map(n => new Intl.NumberFormat("nb", {"notation":"compact","compactDisplay":"long"}).format(n)).join('|')`,
			"\u22120,01|\u22123|\u22123|50 tusen|\u221239 tusen"},
		{`new Intl.NumberFormat("zh-CN", {style:'percent', maximumFractionDigits: 2}).format(-0.25678)`,
			"-25.68%"},
		{`new Intl.NumberFormat("hu", {style:'currency', currency:"EUR"}).format(-1234.5)`,
			"-1234,50\u00a0EUR"},
		{`[1234, 15300, 999999, 1250000, 3e9, -7.5e12].map(n => new Intl.NumberFormat("id", {notation:'compact'}).format(n)).join('|')`,
			"1,2\u00a0rb|15\u00a0rb|1\u00a0jt|1,3\u00a0jt|3\u00a0M|-7,5\u00a0T"},
		{`JSON.stringify(new Intl.NumberFormat("pt-BR", {style:'currency', currency:'EUR'}).formatToParts(-1234.56))`,
			"[{\"type\":\"minusSign\",\"value\":\"-\"},{\"type\":\"currency\",\"value\":\"€\"},{\"type\":\"literal\",\"value\":\"\u00a0\"},{\"type\":\"integer\",\"value\":\"1\"},{\"type\":\"group\",\"value\":\".\"},{\"type\":\"integer\",\"value\":\"234\"},{\"type\":\"decimal\",\"value\":\",\"},{\"type\":\"fraction\",\"value\":\"56\"}]"},
		{`[1999.995,0.000123,12,94610.38,-8247].map(n => new Intl.NumberFormat("id", {"notation":"scientific"}).format(n)).join('|')`,
			"2E3|1,23E-4|1,2E1|9,461E4|-8,247E3"},
		{`[1, 2.5, 1234].map(n => new Intl.NumberFormat("es-ES", {style:'unit', unit:"kilogram", unitDisplay:"narrow"}).format(n)).join('|')`,
			"1kg|2,5kg|1234kg"},
		{`[0, -0, 1, 0.05, 1.25, 2.5, -2.5, 15, 1234.5678, -98765.4321, 1e-7].map(n => new Intl.NumberFormat("ar-EG", {"roundingMode":"ceil"}).format(n)).join('|')`,
			"٠|\u061c-٠|١|٠٫٠٥|١٫٢٥|٢٫٥|\u061c-٢٫٥|١٥|١٬٢٣٤٫٥٦٨|\u061c-٩٨٬٧٦٥٫٤٣٢|٠٫٠٠١"},
		{`[1234, 15300, 999999, 1250000, 3e9, -7.5e12].map(n => new Intl.NumberFormat("tr", {notation:'compact'}).format(n)).join('|')`,
			"1,2\u00a0B|15\u00a0B|1\u00a0Mn|1,3\u00a0Mn|3\u00a0Mr|-7,5\u00a0Tn"},
		{`[0,0,1,-1,1.5,2,3,5,11,21,0.5,0.123456,1234.5,-1234.5678,12345678,1234567.891,0.000001234,1e+21,123456789012,NaN,Infinity,-Infinity,999.999,1000,1e-7].map(n => new Intl.NumberFormat("vi").format(n)).join('|')`,
			"0|0|1|-1|1,5|2|3|5|11|21|0,5|0,123|1.234,5|-1.234,568|12.345.678|1.234.567,891|0|1.000.000.000.000.000.000.000|123.456.789.012|NaN|∞|-∞|999,999|1.000|0"},
		{`[0.000123,12,0.25,16042.89,-63379].map(n => new Intl.NumberFormat("he", {"style":"currency","currency":"CHF","currencyDisplay":"name","currencySign":"accounting"}).format(n)).join('|')`,
			"0.00 פרנק שוויצרי|12.00 פרנק שוויצרי|0.25 פרנק שוויצרי|16,042.89 פרנק שוויצרי|\u200e-63,379.00 פרנק שוויצרי"},
		{`[1, 2.5, 1234].map(n => new Intl.NumberFormat("ko", {style:'unit', unit:"percent", unitDisplay:"short"}).format(n)).join('|')`,
			"1%|2.5%|1,234%"},
		{`[1, 2.5, 1234].map(n => new Intl.NumberFormat("de-DE", {style:'unit', unit:"liter", unitDisplay:"long"}).format(n)).join('|')`,
			"1 Liter|2,5 Liter|1.234 Liter"},
		{`new Intl.NumberFormat("he", {style:'currency', currency:"USD"}).format(-1234.5)`,
			"\u200f\u200e-1,234.50\u00a0\u200f$"},
		{`new Intl.NumberFormat("zh-HK", {notation:'compact', style:'currency', currency:'USD'}).format(1234567)`,
			"US$1.2M"},
		{`new Intl.NumberFormat("vi", {style:'currency', currency:"INR"}).format(-1234.5)`,
			"-1.234,50\u00a0₹"},
		// dtf
		{`new Intl.DateTimeFormat("cs", {dateStyle:"medium", timeZone:'UTC'}).format(Date.UTC(2026, 0, 5, 14, 3, 9, 45))`,
			"5. 1. 2026"},
		{`new Intl.DateTimeFormat("ko", {timeStyle:"full", timeZone:'Europe/Berlin'}).format(Date.UTC(2026, 0, 5, 14, 3, 9, 45))`,
			"오후 3시 3분 9초 중부유럽 표준시"},
		{`new Intl.DateTimeFormat("cs", {timeZone:'UTC'}).formatRange(Date.UTC(2026, 0, 5, 14, 3, 9, 45), Date.UTC(2026, 0, 5, 14, 3, 9, 45) + 86400000 * 3)`,
			"05.01.2026 – 08.01.2026"},
		{`[2093227092000,1884441960000].map(d => new Intl.DateTimeFormat("bn", {"timeZone":"UTC","day":"2-digit","minute":"numeric","weekday":"narrow","hour12":true}).format(d)).join('|')`,
			"০১ বৃ, ৫৮|১৮ ম, ৬"},
		{`new Intl.DateTimeFormat("en-GB", {"timeZone":"America/Denver","dateStyle":"short","timeStyle":"full"}).formatRange(1710101778000, 1753301778000)`,
			"10/03/2024, 14:16:18 Mountain Daylight Time – 23/07/2025, 14:16:18 Mountain Daylight Time"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("ja", {"timeZone":"UTC","hour":"numeric","hourCycle":"h23"}).format(d)).join('|')`,
			"14時|23時|0時|12時"},
		{`[1522941394000,1741336260000].map(d => new Intl.DateTimeFormat("sv", {"timeZone":"Europe/Moscow","second":"numeric"}).format(d)).join('|')`,
			"34|0"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("ja", {"timeZone":"UTC","hour":"numeric","minute":"2-digit"}).format(d)).join('|')`,
			"14:03|23:59|0:30|12:00"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("cs", {"timeZone":"UTC","weekday":"narrow"}).format(d)).join('|')`,
			"P|P|S|S"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("el", {"timeZone":"UTC","weekday":"long"}).format(d)).join('|')`,
			"Δευτέρα|Παρασκευή|Τετάρτη|Τετάρτη"},
		{`[1522941394000,1741336260000].map(d => new Intl.DateTimeFormat("sv", {"timeZone":"Europe/Moscow","second":"numeric"}).format(d)).join('|')`,
			"34|0"},
		{`["UTC","America/New_York","Europe/Berlin","Asia/Kolkata","Asia/Tokyo","Australia/Sydney","America/Los_Angeles","Europe/London"].map(z => new Intl.DateTimeFormat("ar", {timeZone: z, timeZoneName: "long"}).format(Date.UTC(2026, 0, 5, 14, 3, 9, 45))).join('|')`,
			"5\u200f/1\u200f/2026، التوقيت العالمي المنسق|5\u200f/1\u200f/2026، التوقيت الرسمي الشرقي لأمريكا الشمالية|5\u200f/1\u200f/2026، توقيت وسط أوروبا الرسمي|5\u200f/1\u200f/2026، توقيت الهند|5\u200f/1\u200f/2026، توقيت اليابان الرسمي|6\u200f/1\u200f/2026، توقيت شرق أستراليا الصيفي|5\u200f/1\u200f/2026، توقيت المحيط الهادي الرسمي|5\u200f/1\u200f/2026، توقيت غرينتش"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("uk", {"timeZone":"UTC","year":"numeric","month":"long","day":"numeric"}).format(d)).join('|')`,
			"5 січня 2026 р.|31 грудня 1999 р.|1 липня 2026 р.|1 березня 51 р."},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("de-CH", {"timeZone":"UTC","year":"numeric","month":"long","day":"numeric"}).format(d)).join('|')`,
			"5. Januar 2026|31. Dezember 1999|1. Juli 2026|1. März 51"},
		{`new Intl.DateTimeFormat("vi", {"timeZone":"Europe/Istanbul","hour":"numeric"}).formatRange(1223259739000, 1266459739000)`,
			"05 giờ 6/10/2008 – 04 giờ 18/2/2010"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("fi", {"timeZone":"UTC","hour":"numeric","minute":"2-digit"}).format(d)).join('|')`,
			"14.03|23.59|0.30|12.00"},
		{`[1094970252000,839051340000].map(d => new Intl.DateTimeFormat("ar", {"timeZone":"Asia/Dubai","day":"2-digit","timeZoneName":"longGeneric"}).format(d)).join('|')`,
			"12، توقيت الخليج|03، توقيت الخليج"},
		{`JSON.stringify(new Intl.DateTimeFormat("el", {"timeZone":"UTC","second":"numeric"}).resolvedOptions())`,
			"{\"locale\":\"el\",\"calendar\":\"gregory\",\"numberingSystem\":\"latn\",\"timeZone\":\"UTC\",\"second\":\"numeric\"}"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("en-GB", {"timeZone":"UTC","hour":"numeric","timeZoneName":"short"}).format(d)).join('|')`,
			"14 UTC|23 UTC|00 UTC|12 UTC"},
		{`[1039003695000,625441680000].map(d => new Intl.DateTimeFormat("uk", {"timeZone":"UTC","minute":"2-digit"}).format(d)).join('|')`,
			"8|48"},
		{`[2140254361000,495187920000].map(d => new Intl.DateTimeFormat("nb", {"timeZone":"UTC","year":"2-digit"}).format(d)).join('|')`,
			"37|85"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("he", {"timeZone":"UTC","weekday":"long","hour":"numeric"}).format(d)).join('|')`,
			"יום שני, 14|יום שישי, 23|יום רביעי, 0|יום רביעי, 12"},
		{`new Intl.DateTimeFormat("fr-CA", {dateStyle:"long", timeZone:'UTC'}).format(Date.UTC(2026, 0, 5, 14, 3, 9, 45))`,
			"5 janvier 2026"},
		{`[1173418295000,381626760000].map(d => new Intl.DateTimeFormat("th", {"timeZone":"Asia/Dubai","month":"narrow","minute":"numeric","era":"short"}).format(d)).join('|')`,
			"พ.ศ. (เดือน: มี.ค.) 31|พ.ศ. (เดือน: ก.พ.) 26"},
		{`new Date(Date.UTC(2026, 0, 5, 14, 3, 9, 45)).toLocaleDateString("he", {timeZone:'UTC'}) + '|' + new Date(Date.UTC(2026, 0, 5, 14, 3, 9, 45)).toLocaleTimeString("he", {timeZone:'UTC'})`,
			"5.1.2026|14:03:09"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("en-GB", {"timeZone":"UTC","weekday":"long"}).format(d)).join('|')`,
			"Monday|Friday|Wednesday|Wednesday"},
		{`new Intl.DateTimeFormat("ar-EG", {dateStyle:'full', timeStyle:'long', timeZone:'America/New_York'}).format(Date.UTC(2026, 6, 1, 0, 30))`,
			"الثلاثاء، ٣٠ يونيو ٢٠٢٦ في ٨:٣٠:٠٠ م غرينتش-٤"},
		{`JSON.stringify(new Intl.DateTimeFormat("fr-CA", {"timeZone":"Europe/Istanbul","month":"long"}).resolvedOptions())`,
			"{\"locale\":\"fr-CA\",\"calendar\":\"gregory\",\"numberingSystem\":\"latn\",\"timeZone\":\"Europe/Istanbul\",\"month\":\"long\"}"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("uk", {"timeZone":"UTC","minute":"2-digit","second":"2-digit"}).format(d)).join('|')`,
			"03:09|59:59|30:00|00:00"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("sv", {"timeZone":"UTC","month":"short","day":"numeric"}).format(d)).join('|')`,
			"5 jan.|31 dec.|1 juli|1 mars"},
		{`[1421737780000,1386807660000].map(d => new Intl.DateTimeFormat("vi", {"timeZone":"Europe/Paris","timeStyle":"full"}).format(d)).join('|')`,
			"08:09:40 Giờ chuẩn Trung Âu|01:21:00 Giờ chuẩn Trung Âu"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("es-ES", {"timeZone":"UTC","year":"numeric","month":"2-digit","day":"2-digit"}).format(d)).join('|')`,
			"05/01/2026|31/12/1999|01/07/2026|01/03/51"},
		{`new Intl.DateTimeFormat("zh-CN", {dateStyle:"full", timeZone:'UTC'}).format(Date.UTC(2026, 0, 5, 14, 3, 9, 45))`,
			"2026年1月5日星期一"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("ja", {"timeZone":"UTC","weekday":"long"}).format(d)).join('|')`,
			"月曜日|金曜日|水曜日|水曜日"},
		{`[1464870733000,1821888120000].map(d => new Intl.DateTimeFormat("id", {"timeZone":"Asia/Kathmandu","era":"long","month":"narrow","hour12":false}).format(d)).join('|')`,
			"Masehi (bulan: J)|Masehi (bulan: S)"},
		{`JSON.stringify(new Intl.DateTimeFormat("th", {dateStyle:'short', timeStyle:'short'}).resolvedOptions())`,
			"{\"locale\":\"th\",\"calendar\":\"buddhist\",\"numberingSystem\":\"latn\",\"timeZone\":\"UTC\",\"hourCycle\":\"h23\",\"hour12\":false,\"dateStyle\":\"short\",\"timeStyle\":\"short\"}"},
		{`new Intl.DateTimeFormat("fi", {year:'numeric', month:'long', timeZone:'UTC'}).formatRange(Date.UTC(2026, 0, 5, 14, 3, 9, 45), Date.UTC(2026, 0, 5, 14, 3, 9, 45) + 86400000 * 400)`,
			"tammikuu 2026–helmikuu 2027"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("nl", {"timeZone":"UTC","year":"numeric","month":"long","day":"numeric"}).format(d)).join('|')`,
			"5 januari 2026|31 december 1999|1 juli 2026|1 maart 51"},
		{`new Intl.DateTimeFormat("ro", {dateStyle:"long", timeZone:'UTC'}).format(Date.UTC(2026, 0, 5, 14, 3, 9, 45))`,
			"5 ianuarie 2026"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("es-ES", {"timeZone":"UTC","dayPeriod":"short"}).format(d)).join('|')`,
			"de la tarde|de la noche|de la madrugada|del mediodía"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("pt-BR", {"timeZone":"UTC","hour":"numeric","minute":"numeric","hour12":true}).format(d)).join('|')`,
			"2:03 PM|11:59 PM|12:30 AM|12:00 PM"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("es-MX", {"timeZone":"UTC","hour":"numeric","timeZoneName":"short"}).format(d)).join('|')`,
			"2 p.m. UTC|11 p.m. UTC|12 a.m. UTC|12 p.m. UTC"},
		{`new Intl.DateTimeFormat("bn", {timeZone:'UTC'}).format(Date.UTC(2026, 0, 5, 14, 3, 9, 45))`,
			"৫/১/২০২৬"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("el", {"timeZone":"UTC","hour":"numeric","hourCycle":"h23"}).format(d)).join('|')`,
			"14|23|00|12"},
		{`[1623143569000,699125160000].map(d => new Intl.DateTimeFormat("es-MX", {"timeZone":"Asia/Dubai","dateStyle":"long","timeStyle":"full"}).format(d)).join('|')`,
			"8 de junio de 2021 a las 1:12:49 p.m. hora estándar del Golfo|26 de febrero de 1992 a las 9:26:00 p.m. hora estándar del Golfo"},
		{`JSON.stringify(new Intl.DateTimeFormat("de-CH").resolvedOptions())`,
			"{\"locale\":\"de-CH\",\"calendar\":\"gregory\",\"numberingSystem\":\"latn\",\"timeZone\":\"UTC\",\"year\":\"numeric\",\"month\":\"numeric\",\"day\":\"numeric\"}"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("es-MX", {"timeZone":"UTC","hour":"numeric","minute":"numeric","hour12":true}).format(d)).join('|')`,
			"2:03 p.m.|11:59 p.m.|12:30 a.m.|12:00 p.m."},
		{`new Date(Date.UTC(2026, 0, 5, 14, 3, 9, 45)).toLocaleString("pl", {timeZone:'UTC'})`,
			"5.01.2026, 14:03:09"},
		{`new Intl.DateTimeFormat("ar", {timeStyle:"medium", timeZone:'Europe/Berlin'}).format(Date.UTC(2026, 0, 5, 14, 3, 9, 45))`,
			"3:03:09 م"},
		{`[1693014638000,1595920860000].map(d => new Intl.DateTimeFormat("nb", {"timeZone":"America/Chicago","second":"2-digit","weekday":"long","day":"2-digit","hour12":true}).format(d)).join('|')`,
			"fredag 25., 38|tirsdag 28., 0"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("fi", {"timeZone":"UTC","month":"narrow"}).format(d)).join('|')`,
			"T|J|H|M"},
		{`new Intl.DateTimeFormat("zh-CN", {hour:'numeric', minute:'numeric', timeZone:'UTC'}).formatRange(Date.UTC(2026, 0, 5, 14, 3, 9, 45), Date.UTC(2026, 0, 5, 14, 3, 9, 45) + 3600000 * 2)`,
			"14:03–16:03"},
		{`new Intl.DateTimeFormat("de-CH", {dateStyle:"medium", timeZone:'UTC'}).format(Date.UTC(2026, 0, 5, 14, 3, 9, 45))`,
			"05.01.2026"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("hi", {"timeZone":"UTC","year":"2-digit","month":"numeric"}).format(d)).join('|')`,
			"1/26|12/99|7/26|3/51"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("ko", {"timeZone":"UTC","year":"2-digit","month":"numeric"}).format(d)).join('|')`,
			"26. 1.|99. 12.|26. 7.|51. 3."},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("fr-FR", {"timeZone":"UTC","month":"narrow"}).format(d)).join('|')`,
			"J|D|J|M"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("de-DE", {"timeZone":"UTC","weekday":"long"}).format(d)).join('|')`,
			"Montag|Freitag|Mittwoch|Mittwoch"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("vi", {"timeZone":"UTC","hour":"numeric","timeZoneName":"short"}).format(d)).join('|')`,
			"14h UTC|23h UTC|00h UTC|12h UTC"},
		{`[1360497650000,1362545100000].map(d => new Intl.DateTimeFormat("ru", {"timeZone":"Africa/Lagos","weekday":"short","hour":"numeric","second":"numeric"}).format(d)).join('|')`,
			"вс, 13 (секунда: 50)|ср, 5 (секунда: 0)"},
		{`[1304996590000,1883510400000].map(d => new Intl.DateTimeFormat("da", {"timeZone":"America/Denver","dateStyle":"medium","timeStyle":"long"}).format(d)).join('|')`,
			"9. maj 2011, 21.03.10 GMT-6|7. sep. 2029, 15.20.00 GMT-6"},
		{`new Intl.DateTimeFormat("fr-FR", {dateStyle:"medium", timeZone:'UTC'}).format(Date.UTC(2026, 0, 5, 14, 3, 9, 45))`,
			"5 janv. 2026"},
		{`JSON.stringify(new Intl.DateTimeFormat("hu", {"timeZone":"America/Sao_Paulo","dateStyle":"short","timeStyle":"long"}).resolvedOptions())`,
			"{\"locale\":\"hu\",\"calendar\":\"gregory\",\"numberingSystem\":\"latn\",\"timeZone\":\"America/Sao_Paulo\",\"hourCycle\":\"h23\",\"hour12\":false,\"dateStyle\":\"short\",\"timeStyle\":\"long\"}"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("ru", {"timeZone":"UTC","hour":"numeric","dayPeriod":"long"}).format(d)).join('|')`,
			"14|23|0|12"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("fr-FR", {"timeZone":"UTC","minute":"2-digit","second":"2-digit"}).format(d)).join('|')`,
			"03:09|59:59|30:00|00:00"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("nb", {"timeZone":"UTC","year":"numeric","month":"2-digit","day":"2-digit"}).format(d)).join('|')`,
			"05.01.2026|31.12.1999|01.07.2026|01.03.51"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("zh-HK", {"timeZone":"UTC","weekday":"narrow"}).format(d)).join('|')`,
			"一|五|三|三"},
		{`new Intl.DateTimeFormat("fa", {timeStyle:"full", timeZone:'Europe/Berlin'}).format(Date.UTC(2026, 0, 5, 14, 3, 9, 45))`,
			"۱۵:۰۳:۰۹ (وقت عادی مرکز اروپا)"},
		{`new Intl.DateTimeFormat("en-IN", {year:'numeric', month:'long', timeZone:'UTC'}).formatRange(Date.UTC(2026, 0, 5, 14, 3, 9, 45), Date.UTC(2026, 0, 5, 14, 3, 9, 45) + 86400000 * 400)`,
			"January 2026 – February 2027"},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("ru", {"timeZone":"UTC","year":"numeric","month":"long"}).format(d)).join('|')`,
			"январь 2026 г.|декабрь 1999 г.|июль 2026 г.|март 51 г."},
		{`[Date.UTC(2026, 0, 5, 14, 3, 9, 45),Date.UTC(1999, 11, 31, 23, 59, 59),Date.UTC(2026, 6, 1, 0, 30),Date.UTC(-50, 2, 1, 12)].map(d => new Intl.DateTimeFormat("zh-TW", {"timeZone":"UTC","weekday":"narrow"}).format(d)).join('|')`,
			"一|五|三|三"},
		// pr
		{`[0,1,2,3,5,11,22,101,1.5,0.3].map(v => new Intl.PluralRules("en-SG", {type: "ordinal"}).select(v)).join()`,
			"other,one,two,few,other,other,two,one,other,other"},
		{`[1, 1.0, '1.0', 1.5].map(n => new Intl.PluralRules("da", {minimumFractionDigits: 1}).select(n)).join()`,
			"one,one,one,one"},
		{`[0, 1, 2, 3, 4, 5, 6, 7, 10, 11, 12, 14, 19, 20, 21, 22, 25, 100, 101, 102, 111, 1000, 1000000, 0.5, 1.5, 2.1, 1.0, 0.01].map(n => new Intl.PluralRules("en-GB").select(n)).join()`,
			"other,one,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,one,other"},
		{`[0,1,2,3,5,11,22,101,1.5,0.3].map(v => new Intl.PluralRules("en-ZA", {type: "cardinal"}).select(v)).join()`,
			"other,one,other,other,other,other,other,other,other,other"},
		{`[0,1,2,3,5,11,22,101,1.5,0.3].map(v => new Intl.PluralRules("bn", {type: "ordinal"}).select(v)).join()`,
			"other,one,two,two,one,other,other,other,other,other"},
		{`[0,1,2,3,5,11,22,101,1.5,0.3].map(v => new Intl.PluralRules("hi", {type: "ordinal"}).select(v)).join()`,
			"other,one,two,two,other,other,other,other,other,other"},
		{`[0,1,2,3,5,11,22,101,1.5,0.3].map(v => new Intl.PluralRules("en-NZ", {type: "cardinal"}).select(v)).join()`,
			"other,one,other,other,other,other,other,other,other,other"},
		{`JSON.stringify(new Intl.PluralRules("en-US").resolvedOptions())`,
			"{\"locale\":\"en\",\"type\":\"cardinal\",\"notation\":\"standard\",\"minimumIntegerDigits\":1,\"minimumFractionDigits\":0,\"maximumFractionDigits\":3,\"pluralCategories\":[\"one\",\"other\"],\"roundingIncrement\":1,\"roundingMode\":\"halfExpand\",\"roundingPriority\":\"auto\",\"trailingZeroDisplay\":\"auto\"}"},
		{`[0,1,2,3,5,11,22,101,1.5,0.3].map(v => new Intl.PluralRules("sv", {type: "ordinal"}).select(v)).join()`,
			"other,one,one,other,other,other,one,one,other,other"},
		{`[0,1,2,3,5,11,22,101,1.5,0.3].map(v => new Intl.PluralRules("de-LU", {type: "cardinal"}).select(v)).join()`,
			"other,one,other,other,other,other,other,other,other,other"},
		{`[0, 1, 2, 3, 4, 5, 6, 7, 10, 11, 12, 14, 19, 20, 21, 22, 25, 100, 101, 102, 111, 1000, 1000000, 0.5, 1.5, 2.1, 1.0, 0.01].map(n => new Intl.PluralRules("hy").select(n)).join()`,
			"one,one,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,one,one,other,one,one"},
		{`[0, 1, 2, 3, 4, 5, 6, 7, 10, 11, 12, 14, 19, 20, 21, 22, 25, 100, 101, 102, 111, 1000, 1000000, 0.5, 1.5, 2.1, 1.0, 0.01].map(n => new Intl.PluralRules("pt-BR").select(n)).join()`,
			"one,one,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,other,many,one,one,other,one,one"},
		{`[1, 1.0, '1.0', 1.5].map(n => new Intl.PluralRules("en-GB", {minimumFractionDigits: 1}).select(n)).join()`,
			"other,other,other,other"},
		{`[0,1,2,3,5,11,22,101,1.5,0.3].map(v => new Intl.PluralRules("af", {type: "cardinal"}).select(v)).join()`,
			"other,one,other,other,other,other,other,other,other,other"},
		{`JSON.stringify(new Intl.PluralRules("nl").resolvedOptions())`,
			"{\"locale\":\"nl\",\"type\":\"cardinal\",\"notation\":\"standard\",\"minimumIntegerDigits\":1,\"minimumFractionDigits\":0,\"maximumFractionDigits\":3,\"pluralCategories\":[\"one\",\"other\"],\"roundingIncrement\":1,\"roundingMode\":\"halfExpand\",\"roundingPriority\":\"auto\",\"trailingZeroDisplay\":\"auto\"}"},
		{`JSON.stringify(new Intl.PluralRules("ga").resolvedOptions())`,
			"{\"locale\":\"ga\",\"type\":\"cardinal\",\"notation\":\"standard\",\"minimumIntegerDigits\":1,\"minimumFractionDigits\":0,\"maximumFractionDigits\":3,\"pluralCategories\":[\"one\",\"two\",\"few\",\"many\",\"other\"],\"roundingIncrement\":1,\"roundingMode\":\"halfExpand\",\"roundingPriority\":\"auto\",\"trailingZeroDisplay\":\"auto\"}"},
		// rtf
		{`[[-1,'day'],[1,'day'],[0,'day'],[-3,'hour'],[2,'week'],[-1,'month'],[5,'year'],[-10,'second'],[1,'quarter'],[-2,'minute'],[1.5,'day']].map(([v,u]) => new Intl.RelativeTimeFormat("ar-EG", {style:"narrow"}).format(v, u)).join('|')`,
			"قبل يوم واحد|خلال يوم واحد|خلال ٠ يوم|قبل ٣ ساعات|خلال أسبوعين|قبل شهر واحد|خلال ٥ سنوات|قبل ١٠ ثوانٍ|خلال ربع سنة واحد|قبل دقيقتين|خلال ١٫٥ يوم"},
		{`[[-1,'day'],[1,'day'],[0,'day'],[-3,'hour'],[2,'week'],[-1,'month'],[5,'year'],[-10,'second'],[1,'quarter'],[-2,'minute'],[1.5,'day']].map(([v,u]) => new Intl.RelativeTimeFormat("cs", {style:"long"}).format(v, u)).join('|')`,
			"před 1 dnem|za 1 den|za 0 dní|před 3 hodinami|za 2 týdny|před 1 měsícem|za 5 let|před 10 sekundami|za 1 čtvrtletí|před 2 minutami|za 1,5 dne"},
		{`[[-1,'day'],[1,'day'],[0,'day'],[-1,'week'],[0,'year'],[1,'month'],[0,'second'],[-2,'day'],[2,'day']].map(([v,u]) => new Intl.RelativeTimeFormat("hu", {style:"long", numeric:'auto'}).format(v, u)).join('|')`,
			"tegnap|holnap|ma|előző hét|ez az év|következő hónap|most|tegnapelőtt|holnapután"},
		{`[[-1,'day'],[1,'day'],[0,'day'],[-3,'hour'],[2,'week'],[-1,'month'],[5,'year'],[-10,'second'],[1,'quarter'],[-2,'minute'],[1.5,'day']].map(([v,u]) => new Intl.RelativeTimeFormat("es-MX", {style:"long"}).format(v, u)).join('|')`,
			"hace 1 día|dentro de 1 día|dentro de 0 días|hace 3 horas|dentro de 2 semanas|hace 1 mes|dentro de 5 años|hace 10 segundos|en 1 trimestre|hace 2 minutos|dentro de 1.5 días"},
		{`JSON.stringify(new Intl.RelativeTimeFormat("en-GB").resolvedOptions())`,
			"{\"locale\":\"en-GB\",\"style\":\"long\",\"numeric\":\"always\",\"numberingSystem\":\"latn\"}"},
		{`[[-1,'day'],[1,'day'],[0,'day'],[-1,'week'],[0,'year'],[1,'month'],[0,'second'],[-2,'day'],[2,'day']].map(([v,u]) => new Intl.RelativeTimeFormat("zh-CN", {style:"short", numeric:'auto'}).format(v, u)).join('|')`,
			"昨天|明天|今天|上周|今年|下个月|现在|前天|后天"},
		{`[[-1,'day'],[1,'day'],[0,'day'],[-1,'week'],[0,'year'],[1,'month'],[0,'second'],[-2,'day'],[2,'day']].map(([v,u]) => new Intl.RelativeTimeFormat("uk", {style:"narrow", numeric:'auto'}).format(v, u)).join('|')`,
			"учора|завтра|сьогодні|минулого тижня|цього року|наст. міс.|зараз|позавчора|післязавтра"},
		{`[[-1,'day'],[1,'day'],[0,'day'],[-3,'hour'],[2,'week'],[-1,'month'],[5,'year'],[-10,'second'],[1,'quarter'],[-2,'minute'],[1.5,'day']].map(([v,u]) => new Intl.RelativeTimeFormat("ja", {style:"long"}).format(v, u)).join('|')`,
			"1 日前|1 日後|0 日後|3 時間前|2 週間後|1 か月前|5 年後|10 秒前|1 四半期後|2 分前|1.5 日後"},
		{`[[-1,'day'],[1,'day'],[0,'day'],[-3,'hour'],[2,'week'],[-1,'month'],[5,'year'],[-10,'second'],[1,'quarter'],[-2,'minute'],[1.5,'day']].map(([v,u]) => new Intl.RelativeTimeFormat("he", {style:"narrow"}).format(v, u)).join('|')`,
			"לפני יום אחד (1)|בעוד יום אחד (1)|בעוד 0 ימים|לפני 3 שע׳|בעוד שבועיים (2)|לפני חו׳ (1)|בעוד 5 שנים|לפני 10 שנ׳|בעוד רבע׳ אחד (1)|לפני 2 דק׳|בעוד 1.5 ימים"},
		{`[[-1,'day'],[1,'day'],[0,'day'],[-3,'hour'],[2,'week'],[-1,'month'],[5,'year'],[-10,'second'],[1,'quarter'],[-2,'minute'],[1.5,'day']].map(([v,u]) => new Intl.RelativeTimeFormat("en-US", {style:"short"}).format(v, u)).join('|')`,
			"1 day ago|in 1 day|in 0 days|3 hr. ago|in 2 wk.|1 mo. ago|in 5 yr.|10 sec. ago|in 1 qtr.|2 min. ago|in 1.5 days"},
		{`[[-1,'day'],[1,'day'],[0,'day'],[-3,'hour'],[2,'week'],[-1,'month'],[5,'year'],[-10,'second'],[1,'quarter'],[-2,'minute'],[1.5,'day']].map(([v,u]) => new Intl.RelativeTimeFormat("en-GB", {style:"long"}).format(v, u)).join('|')`,
			"1 day ago|in 1 day|in 0 days|3 hours ago|in 2 weeks|1 month ago|in 5 years|10 seconds ago|in 1 quarter|2 minutes ago|in 1.5 days"},
		{`[[-1,'day'],[1,'day'],[0,'day'],[-3,'hour'],[2,'week'],[-1,'month'],[5,'year'],[-10,'second'],[1,'quarter'],[-2,'minute'],[1.5,'day']].map(([v,u]) => new Intl.RelativeTimeFormat("th", {style:"long"}).format(v, u)).join('|')`,
			"1 วันที่ผ่านมา|ในอีก 1 วัน|ในอีก 0 วัน|3 ชั่วโมงที่ผ่านมา|ในอีก 2 สัปดาห์|1 เดือนที่ผ่านมา|ในอีก 5 ปี|10 วินาทีที่ผ่านมา|ในอีก 1 ไตรมาส|2 นาทีที่ผ่านมา|ในอีก 1.5 วัน"},
		{`[-1,1,0,2,-2,5,-10,21,1.5].map(v => new Intl.RelativeTimeFormat("id", {"style":"narrow","numeric":"auto"}).format(v, "quarter")).join('|')`,
			"krtl lalu|krtl berikutnya|krtl ini|dlm 2 krtl.|2 krtl. lalu|dlm 5 krtl.|10 krtl. lalu|dlm 21 krtl.|dlm 1,5 krtl."},
		{`[[-1,'day'],[1,'day'],[0,'day'],[-3,'hour'],[2,'week'],[-1,'month'],[5,'year'],[-10,'second'],[1,'quarter'],[-2,'minute'],[1.5,'day']].map(([v,u]) => new Intl.RelativeTimeFormat("zh-HK", {style:"narrow"}).format(v, u)).join('|')`,
			"1日前|1日後|0日後|3小時前|2星期後|1個月前|5年後|10秒前|+1Q|2分前|1.5日後"},
		{`JSON.stringify(new Intl.RelativeTimeFormat("es-ES").resolvedOptions())`,
			"{\"locale\":\"es-ES\",\"style\":\"long\",\"numeric\":\"always\",\"numberingSystem\":\"latn\"}"},
		{`[[-1,'day'],[1,'day'],[0,'day'],[-1,'week'],[0,'year'],[1,'month'],[0,'second'],[-2,'day'],[2,'day']].map(([v,u]) => new Intl.RelativeTimeFormat("he", {style:"short", numeric:'auto'}).format(v, u)).join('|')`,
			"אתמול|מחר|היום|השבוע שעבר|השנה|החודש הבא|עכשיו|שלשום|מחרתיים"},
		{`[-1,1,0,2,-2,5,-10,21,1.5].map(v => new Intl.RelativeTimeFormat("ko", {"style":"narrow","numeric":"always"}).format(v, "week")).join('|')`,
			"1주 전|1주 후|0주 후|2주 후|2주 전|5주 후|10주 전|21주 후|1.5주 후"},
		{`[-1,1,0,2,-2,5,-10,21,1.5].map(v => new Intl.RelativeTimeFormat("tr", {"style":"narrow","numeric":"auto"}).format(v, "second")).join('|')`,
			"1 sn. önce|1 sn. sonra|şimdi|2 sn. sonra|2 sn. önce|5 sn. sonra|10 sn. önce|21 sn. sonra|1,5 sn. sonra"},
		{`[-1,1,0,2,-2,5,-10,21,1.5].map(v => new Intl.RelativeTimeFormat("uk", {"style":"long","numeric":"auto"}).format(v, "quarter")).join('|')`,
			"минулого кварталу|наступного кварталу|цього кварталу|через 2 квартали|2 квартали тому|через 5 кварталів|10 кварталів тому|через 21 квартал|через 1,5 кварталу"},
		{`[[-1,'day'],[1,'day'],[0,'day'],[-1,'week'],[0,'year'],[1,'month'],[0,'second'],[-2,'day'],[2,'day']].map(([v,u]) => new Intl.RelativeTimeFormat("el", {style:"short", numeric:'auto'}).format(v, u)).join('|')`,
			"χθες|αύριο|σήμερα|προηγ. εβδομάδα|φέτος|επόμ. μήνας|τώρα|προχθές|μεθαύριο"},
		// lf
		{`[['A'], ['A','B'], ['A','B','C'], ['A','B','C','D']].map(a => new Intl.ListFormat("nl", {type:"unit", style:"long"}).format(a)).join('|')`,
			"A|A en B|A, B en C|A, B, C en D"},
		{`[['A'], ['A','B'], ['A','B','C'], ['A','B','C','D']].map(a => new Intl.ListFormat("bn", {type:"conjunction", style:"narrow"}).format(a)).join('|')`,
			"A|A, B|A, B, C|A, B, C, D"},
		{`[['x'], ['x','y'], ['x','y','z'], ['uno','otro','ocho','hijo']].map(a => new Intl.ListFormat("ru", {type: "unit", style: "short"}).format(a)).join('|')`,
			"x|x y|x y z|uno otro ocho hijo"},
		{`[['A'], ['A','B'], ['A','B','C'], ['A','B','C','D']].map(a => new Intl.ListFormat("es-ES", {type:"disjunction", style:"short"}).format(a)).join('|')`,
			"A|A o B|A, B o C|A, B, C o D"},
		{`[['A'], ['A','B'], ['A','B','C'], ['A','B','C','D']].map(a => new Intl.ListFormat("ja", {type:"disjunction", style:"narrow"}).format(a)).join('|')`,
			"A|AまたはB|A、B、またはC|A、B、C、またはD"},
		{`[['A'], ['A','B'], ['A','B','C'], ['A','B','C','D']].map(a => new Intl.ListFormat("da", {type:"disjunction", style:"short"}).format(a)).join('|')`,
			"A|A el. B|A, B el. C|A, B, C el. D"},
		{`[['A'], ['A','B'], ['A','B','C'], ['A','B','C','D']].map(a => new Intl.ListFormat("fr-FR", {type:"conjunction", style:"short"}).format(a)).join('|')`,
			"A|A et B|A, B et C|A, B, C et D"},
		{`[['A'], ['A','B'], ['A','B','C'], ['A','B','C','D']].map(a => new Intl.ListFormat("ro", {type:"disjunction", style:"short"}).format(a)).join('|')`,
			"A|A sau B|A, B sau C|A, B, C sau D"},
		{`[['A'], ['A','B'], ['A','B','C'], ['A','B','C','D']].map(a => new Intl.ListFormat("tr", {type:"disjunction", style:"long"}).format(a)).join('|')`,
			"A|A veya B|A, B veya C|A, B, C veya D"},
		{`[['A'], ['A','B'], ['A','B','C'], ['A','B','C','D']].map(a => new Intl.ListFormat("id", {type:"unit", style:"long"}).format(a)).join('|')`,
			"A|A, B|A, B, C|A, B, C, D"},
		{`[['x'], ['x','y'], ['x','y','z'], ['uno','otro','ocho','hijo']].map(a => new Intl.ListFormat("en-GB", {type: "conjunction", style: "short"}).format(a)).join('|')`,
			"x|x and y|x, y and z|uno, otro, ocho and hijo"},
		{`[['A'], ['A','B'], ['A','B','C'], ['A','B','C','D']].map(a => new Intl.ListFormat("zh-CN", {type:"unit", style:"long"}).format(a)).join('|')`,
			"A|AB|ABC|ABCD"},
		{`[['A'], ['A','B'], ['A','B','C'], ['A','B','C','D']].map(a => new Intl.ListFormat("zh-CN", {type:"disjunction", style:"short"}).format(a)).join('|')`,
			"A|A或B|A、B或C|A、B、C或D"},
		{`[['A'], ['A','B'], ['A','B','C'], ['A','B','C','D']].map(a => new Intl.ListFormat("de-DE", {type:"conjunction", style:"long"}).format(a)).join('|')`,
			"A|A und B|A, B und C|A, B, C und D"},
		// dn
		{`['USD', 'EUR', 'JPY', 'CHF', 'XXX'].map(c => new Intl.DisplayNames("en-US", {type:'currency'}).of(c)).join('|')`,
			"US Dollar|Euro|Japanese Yen|Swiss Franc|XXX"},
		{`['era', 'year', 'month', 'weekday', 'day', 'hour', 'timeZoneName'].map(c => new Intl.DisplayNames("fa", {type:'dateTimeField'}).of(c)).join('|')`,
			"دوره|سال|ماه|روز هفته|روز|ساعت|منطقهٔ زمانی"},
		{`['de', 'en-US', 'en-GB', 'zh-Hans'].map(c => new Intl.DisplayNames("vi", {type:'language', languageDisplay:'standard'}).of(c)).join('|')`,
			"Tiếng Đức|Tiếng Anh (Hoa Kỳ)|Tiếng Anh (Vương quốc Anh)|Tiếng Trung (Giản thể)"},
		{`['de', 'en-US', 'en-GB', 'zh-Hans'].map(c => new Intl.DisplayNames("fr-CA", {type:'language', languageDisplay:'standard'}).of(c)).join('|')`,
			"allemand|anglais (États-Unis)|anglais (Royaume-Uni)|chinois (idéogrammes han simplifiés)"},
		{`['de', 'en', 'en-US', 'en-GB', 'fr-CA', 'zh-Hans', 'zh-Hant-TW', 'es-419', 'pt-BR', 'nl-BE', 'ar', 'ja', 'sr-Latn', 'yue', 'zz'].map(c => new Intl.DisplayNames("nb", {type:'language'}).of(c)).join('|')`,
			"tysk|engelsk|engelsk (USA)|engelsk (Storbritannia)|fransk (Canada)|forenklet kinesisk|kinesisk (tradisjonell, Taiwan)|spansk (Latin-Amerika)|portugisisk (Brasil)|flamsk|arabisk|japansk|serbisk (latinsk)|kantonesisk|zz"},
		{`['US', 'GB', 'HK'].map(c => new Intl.DisplayNames("nl", {type:'region', style:'short'}).of(c)).join('|')`,
			"VS|VK|Hongkong"},
		{`['de', 'en', 'en-US', 'en-GB', 'fr-CA', 'zh-Hans', 'zh-Hant-TW', 'es-419', 'pt-BR', 'nl-BE', 'ar', 'ja', 'sr-Latn', 'yue', 'zz'].map(c => new Intl.DisplayNames("ko", {type:'language'}).of(c)).join('|')`,
			"독일어|영어|영어(미국)|영어(영국)|프랑스어(캐나다)|중국어(간체)|중국어(번체, 대만)|스페인어(라틴 아메리카)|포르투갈어(브라질)|플라망어|아랍어|일본어|세르비아어(로마자)|광둥어|zz"},
		{`['Latn', 'Cyrl', 'Hans', 'Arab'].map(c => new Intl.DisplayNames("bn", {type:'script'}).of(c)).join('|')`,
			"ল্যাটিন|সিরিলিক|সরলীকৃত|আরবি"},
		{`['USD', 'EUR', 'JPY', 'CHF', 'XXX'].map(c => new Intl.DisplayNames("hi", {type:'currency'}).of(c)).join('|')`,
			"यूएस डॉलर|यूरो|जापानी येन|स्विस फ़्रैंक|XXX"},
		{`['US', 'DE', 'CH', 'GB', 'JP', 'CN', 'HK', '419', '001', 'EU', 'ZZ', 'MK', 'CI'].map(c => new Intl.DisplayNames("sv", {type:'region'}).of(c)).join('|')`,
			"USA|Tyskland|Schweiz|Storbritannien|Japan|Kina|Hongkong|Latinamerika|001|Europeiska unionen|okänd region|Nordmakedonien|Elfenbenskusten"},
		{`['US', 'GB', 'HK'].map(c => new Intl.DisplayNames("tr", {type:'region', style:'short'}).of(c)).join('|')`,
			"ABD|BK|Hong Kong"},
		{`["GBP","CNY","INR","BRL","RUB","MXN","KRW"].map(c => new Intl.DisplayNames("th", {type: "currency", style: "long"}).of(c)).join('|')`,
			"ปอนด์สเตอร์ลิง (สหราชอาณาจักร)|หยวนจีน|รูปีอินเดีย|เรียลบราซิล|รูเบิลรัสเซีย|เปโซเม็กซิโก|วอนเกาหลีใต้"},
		{`['Latn', 'Cyrl', 'Hans', 'Arab'].map(c => new Intl.DisplayNames("hu", {type:'script'}).of(c)).join('|')`,
			"Latin|Cirill|Egyszerűsített|Arab"},
		{`['era', 'year', 'month', 'weekday', 'day', 'hour', 'timeZoneName'].map(c => new Intl.DisplayNames("pt-BR", {type:'dateTimeField'}).of(c)).join('|')`,
			"era|ano|mês|dia da semana|dia|hora|fuso horário"},
		{`['Latn', 'Cyrl', 'Hans', 'Arab'].map(c => new Intl.DisplayNames("sv", {type:'script'}).of(c)).join('|')`,
			"latinska|kyrilliska|förenklad|arabiska"},
		{`['Latn', 'Cyrl', 'Hans', 'Arab'].map(c => new Intl.DisplayNames("ar", {type:'script'}).of(c)).join('|')`,
			"اللاتينية|السيريلية|المبسطة|العربية"},
		// loc
		{`(() => { const l = new Intl.Locale("ar"); return [l.toString(), l.baseName, l.language, l.script, l.region, l.maximize().toString(), l.minimize().toString()].join('|') })()`,
			"ar|ar|ar|||ar-Arab-EG|ar"},
		{`(() => { const l = new Intl.Locale("zh-Hant"); return [l.toString(), l.baseName, l.language, l.script, l.region, l.maximize().toString(), l.minimize().toString()].join('|') })()`,
			"zh-Hant|zh-Hant|zh|Hant||zh-Hant-TW|zh-TW"},
		{`(() => { const l = new Intl.Locale("ja-JP-u-ca-japanese"); return [l.toString(), l.baseName, l.language, l.script, l.region, l.maximize().toString(), l.minimize().toString()].join('|') })()`,
			"ja-JP-u-ca-japanese|ja-JP|ja||JP|ja-Jpan-JP-u-ca-japanese|ja-u-ca-japanese"},
		{`(() => { const l = new Intl.Locale("ji"); return [l.toString(), l.baseName, l.language, l.script, l.region, l.maximize().toString(), l.minimize().toString()].join('|') })()`,
			"yi|yi|yi|||yi-Hebr-UA|yi"},
		{`(() => { const l = new Intl.Locale("en-u-hc-h12"); return [l.toString(), l.baseName, l.language, l.script, l.region, l.maximize().toString(), l.minimize().toString()].join('|') })()`,
			"en-u-hc-h12|en|en|||en-Latn-US-u-hc-h12|en-u-hc-h12"},
		{`(() => { const l = new Intl.Locale("zh"); return [l.toString(), l.baseName, l.language, l.script, l.region, l.maximize().toString(), l.minimize().toString()].join('|') })()`,
			"zh|zh|zh|||zh-Hans-CN|zh"},
		{`(() => { const l = new Intl.Locale("iw"); return [l.toString(), l.baseName, l.language, l.script, l.region, l.maximize().toString(), l.minimize().toString()].join('|') })()`,
			"he|he|he|||he-Hebr-IL|he"},
		{`(() => { const l = new Intl.Locale("hi-Latn"); return [l.toString(), l.baseName, l.language, l.script, l.region, l.maximize().toString(), l.minimize().toString()].join('|') })()`,
			"hi-Latn|hi-Latn|hi|Latn||hi-Latn-IN|hi-Latn"},
		{`(() => { const l = new Intl.Locale("no"); return [l.toString(), l.baseName, l.language, l.script, l.region, l.maximize().toString(), l.minimize().toString()].join('|') })()`,
			"no|no|no|||no-Latn-NO|no"},
		{`(() => { const l = new Intl.Locale("sr-ME"); return [l.toString(), l.baseName, l.language, l.script, l.region, l.maximize().toString(), l.minimize().toString()].join('|') })()`,
			"sr-ME|sr-ME|sr||ME|sr-Latn-ME|sr-ME"},
		// coll
		{`[['a','A'],['a','á'],['a','b'],['ä','a'],['resume','RÉSUMÉ'],['a1','a01'],['x-y','xy'],['ß','ss']].map(([a,b]) => new Intl.Collator('en', {"ignorePunctuation":true}).compare(a, b)).join()`,
			"-1,-1,-1,1,-1,1,0,1"},
		{`["Banana","apple","Cherry","date","Éclair","eagle","zeta","Ångström","ångel","Øl","ol","Mañana","manana","straße","strasse","Zürich","zurich","éte","ete","10","9","ü","u"].sort(new Intl.Collator("el").compare).join(' ')`,
			"10 9 ångel Ångström apple Banana Cherry date eagle Éclair ete éte manana Mañana ol Øl strasse straße u ü zeta zurich Zürich"},
		{`["Banana","apple","Cherry","date","Éclair","eagle","zeta","Ångström","ångel","Øl","ol","Mañana","manana","straße","strasse","Zürich","zurich","éte","ete","10","9","ü","u"].sort(new Intl.Collator("cs").compare).join(' ')`,
			"10 9 ångel Ångström apple Banana date eagle Éclair ete éte Cherry manana Mañana ol Øl strasse straße u ü zeta zurich Zürich"},
		{`["Banana","apple","Cherry","date","Éclair","eagle","zeta","Ångström","ångel","Øl","ol","Mañana","manana","straße","strasse","Zürich","zurich","éte","ete","10","9","ü","u"].sort(new Intl.Collator("pl").compare).join(' ')`,
			"10 9 ångel Ångström apple Banana Cherry date eagle Éclair ete éte manana Mañana ol Øl strasse straße u ü zeta zurich Zürich"},
		{`["Banana","apple","Cherry","date","Éclair","eagle","zeta","Ångström","ångel","Øl","ol","Mañana","manana","straße","strasse","Zürich","zurich","éte","ete","10","9","ü","u"].sort(new Intl.Collator("ja").compare).join(' ')`,
			"10 9 ångel Ångström apple Banana Cherry date eagle Éclair ete éte manana Mañana ol Øl strasse straße u ü zeta zurich Zürich"},
		{`["Banana","apple","Cherry","date","Éclair","eagle","zeta","Ångström","ångel","Øl","ol","Mañana","manana","straße","strasse","Zürich","zurich","éte","ete","10","9","ü","u"].sort(new Intl.Collator("uk").compare).join(' ')`,
			"10 9 ångel Ångström apple Banana Cherry date eagle Éclair ete éte manana Mañana ol Øl strasse straße u ü zeta zurich Zürich"},
		{`["Banana","apple","Cherry","date","Éclair","eagle","zeta","Ångström","ångel","Øl","ol","Mañana","manana","straße","strasse","Zürich","zurich","éte","ete","10","9","ü","u"].sort(new Intl.Collator("en-GB").compare).join(' ')`,
			"10 9 ångel Ångström apple Banana Cherry date eagle Éclair ete éte manana Mañana ol Øl strasse straße u ü zeta zurich Zürich"},
		{`["Banana","apple","Cherry","date","Éclair","eagle","zeta","Ångström","ångel","Øl","ol","Mañana","manana","straße","strasse","Zürich","zurich","éte","ete","10","9","ü","u"].sort(new Intl.Collator("nl").compare).join(' ')`,
			"10 9 ångel Ångström apple Banana Cherry date eagle Éclair ete éte manana Mañana ol Øl strasse straße u ü zeta zurich Zürich"},
		// seg
		{`JSON.stringify([...new Intl.Segmenter("ar", {granularity:"grapheme"}).segment("مرحبا بالعالم.")].map(x => [x.segment, x.index, x.isWordLike]))`,
			"[[\"م\",0,null],[\"ر\",1,null],[\"ح\",2,null],[\"ب\",3,null],[\"ا\",4,null],[\" \",5,null],[\"ب\",6,null],[\"ا\",7,null],[\"ل\",8,null],[\"ع\",9,null],[\"ا\",10,null],[\"ل\",11,null],[\"م\",12,null],[\".\",13,null]]"},
		{`JSON.stringify([...new Intl.Segmenter("th", {granularity:"sentence"}).segment("สวัสดีครับ")].map(x => [x.segment, x.index, x.isWordLike]))`,
			"[[\"สวัสดีครับ\",0,null]]"},
		{`JSON.stringify([...new Intl.Segmenter("th", {granularity:"grapheme"}).segment("สวัสดีครับ")].map(x => [x.segment, x.index, x.isWordLike]))`,
			"[[\"ส\",0,null],[\"วั\",1,null],[\"ส\",3,null],[\"ดี\",4,null],[\"ค\",6,null],[\"รั\",7,null],[\"บ\",9,null]]"},
		{`JSON.stringify([...new Intl.Segmenter("ar", {granularity:"word"}).segment("مرحبا بالعالم.")].map(x => [x.segment, x.index, x.isWordLike]))`,
			"[[\"مرحبا\",0,true],[\" \",5,false],[\"بالعالم\",6,true],[\".\",13,false]]"},
		{`JSON.stringify([...new Intl.Segmenter("ja", {granularity:"sentence"}).segment("今日は良い天気です。明日も。")].map(x => [x.segment, x.index, x.isWordLike]))`,
			"[[\"今日は良い天気です。\",0,null],[\"明日も。\",10,null]]"},
		// misc
		{`-0.5.toLocaleString("zh") + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleString("zh", {timeZone: 'UTC'}) + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleDateString("zh", {timeZone: 'UTC', dateStyle: 'medium'})`,
			"-0.5|2026/4/9 07:05:00|2026年4月9日"},
		{`JSON.stringify(Intl.NumberFormat.supportedLocalesOf(['de-CH', 'xx', 'en-ZZ', 'cy', 'tlh', 'zh-Hant-TW']))`,
			"[\"de-CH\",\"en-ZZ\",\"zh-Hant-TW\"]"},
		{`(() => { try { new Intl.DateTimeFormat('en', {timeZone: 'Mars/Base'}) } catch (e) { return String(e) } })()`,
			"RangeError: Invalid time zone specified: Mars/Base"},
		{`-0.5.toLocaleString("ja") + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleString("ja", {timeZone: 'UTC'}) + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleDateString("ja", {timeZone: 'UTC', dateStyle: 'medium'})`,
			"-0.5|2026/4/9 7:05:00|2026/04/09"},
		{`-0.5.toLocaleString("vi") + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleString("vi", {timeZone: 'UTC'}) + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleDateString("vi", {timeZone: 'UTC', dateStyle: 'medium'})`,
			"NaN|07:05:00 9/4/2026|9 thg 4, 2026"},
		{`1234.5.toLocaleString("zh") + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleString("zh", {timeZone: 'UTC'}) + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleDateString("zh", {timeZone: 'UTC', dateStyle: 'medium'})`,
			"1,234.5|2026/4/9 07:05:00|2026年4月9日"},
		{`1234.5.toLocaleString("ru") + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleString("ru", {timeZone: 'UTC'}) + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleDateString("ru", {timeZone: 'UTC', dateStyle: 'medium'})`,
			"1\u00a0234,5|09.04.2026, 07:05:00|9 апр. 2026 г."},
		{`(() => { try { new Date(NaN).toLocaleString() ; return new Date(NaN).toLocaleString() } catch (e) { return String(e) } })()`,
			"Invalid Date"},
		{`1234.5.toLocaleString("hr") + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleString("hr", {timeZone: 'UTC'}) + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleDateString("hr", {timeZone: 'UTC', dateStyle: 'medium'})`,
			"1.234,5|09. 04. 2026. 07:05:00|9. tra 2026."},
		{`1234.5.toLocaleString("ja") + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleString("ja", {timeZone: 'UTC'}) + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleDateString("ja", {timeZone: 'UTC', dateStyle: 'medium'})`,
			"1,234.5|2026/4/9 7:05:00|2026/04/09"},
		{`-0.5.toLocaleString("es-US") + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleString("es-US", {timeZone: 'UTC'}) + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleDateString("es-US", {timeZone: 'UTC', dateStyle: 'medium'})`,
			"-0.5|9/4/2026, 7:05:00 a.m.|9 abr 2026"},
		{`-0.5.toLocaleString("nl-BE") + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleString("nl-BE", {timeZone: 'UTC'}) + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleDateString("nl-BE", {timeZone: 'UTC', dateStyle: 'medium'})`,
			"NaN|9/4/2026, 07:05:00|9 apr 2026"},
		{`-0.5.toLocaleString("sw") + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleString("sw", {timeZone: 'UTC'}) + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleDateString("sw", {timeZone: 'UTC', dateStyle: 'medium'})`,
			"-0.5|9/4/2026, 07:05:00|9 Apr 2026"},
		{`-0.5.toLocaleString("da") + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleString("da", {timeZone: 'UTC'}) + '|' + new Date(Date.UTC(2026, 3, 9, 7, 5)).toLocaleDateString("da", {timeZone: 'UTC', dateStyle: 'medium'})`,
			"NaN|9.4.2026, 07.05.00|9. apr. 2026"},
	} {
		v, err := r.Eval("intl", c.src)
		got := ""
		if err != nil {
			got, _, _ = strings.Cut("THROW "+err.Error(), "\n")
		} else {
			got = v.String()
		}
		if got != c.want {
			t.Errorf("%s\n got  %q\n want %q", c.src, got, c.want)
		}
	}
}

// TestIntlDefaultLocale checks that the default locale is the runtime's
// (a browser's navigator.language) and what toLocaleString uses.
func TestIntlDefaultLocale(t *testing.T) {
	r := New()
	r.SetTimeZone(time.UTC)
	r.SetLocale("de-DE")
	for _, c := range [][2]string{
		{`new Intl.NumberFormat().resolvedOptions().locale`, "de-DE"},
		{`(1234567.891).toLocaleString()`, "1.234.567,891"},
		{`new Date(Date.UTC(2026, 0, 5, 14, 3)).toLocaleString()`, "5.1.2026, 14:03:00"},
		{`new Date(Date.UTC(2026, 0, 5)).toLocaleDateString(undefined, {dateStyle: 'long'})`, "5. Januar 2026"},
		{`['b', 'ä', 'a', 'z'].sort((x, y) => x.localeCompare(y)).join('')`, "aäbz"},
		{`new Intl.DateTimeFormat().resolvedOptions().timeZone`, "UTC"},
	} {
		v, err := r.Eval("intl", c[0])
		if err != nil || v.String() != c[1] {
			t.Errorf("%s = %v (%v), want %q", c[0], v, err, c[1])
		}
	}
}

func TestIntlLegacyFormatters(t *testing.T) {
	got := runJS(t, `
  let first;
  const result=[];
  for(const C of [Intl.NumberFormat,Intl.DateTimeFormat]){
    const o=Object.create(C.prototype);
    const options={timeZone:"UTC"};
    Object.defineProperty(C,Symbol.hasInstance,{value:()=>false});
    const wrapper=C.call(o,"en-US",options);
    const k=Object.getOwnPropertySymbols(o)[0];
    const d=Object.getOwnPropertyDescriptor(o,k);
    if(!first)first=k;
    result.push(wrapper===o,first===k,!d.writable&&!d.configurable&&!d.enumerable,
     o.format===d.value.format,o.format(0)===new C("en-US",options).format(0),
     o.resolvedOptions().locale==="en-US");
    for(const f of [()=>C.call(o),()=>o.formatToParts(0),()=>o.formatRange(0,1)]){
     try{f();result.push(false)}catch(e){result.push(e instanceof TypeError)}
    }
    const original=new C("de-DE");
    C.call(original,"en-US");
    result.push(original.resolvedOptions().locale==="de-DE");
  }
  [result.length,result.every(Boolean)].join()
 `)
	if got != "20,true" {
		t.Fatal(got)
	}
}

func TestIntlContextualCase(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`"I\u0323\u0307".toLocaleLowerCase("az")`, "i\u0323"},
		{`"I\u0301\u0307".toLocaleLowerCase("tr")`, "\u0131\u0301\u0307"},
		{`"J\u0323\u0301".toLocaleLowerCase("lt-LT")`, "j\u0307\u0323\u0301"},
		{`"i\u{101fd}\u0307".toLocaleUpperCase("lt")`, "I\U000101fd"},
		{`"I\ud800\u0307".toLocaleLowerCase("tr")==="\u0131\ud800\u0307"`, "true"},
		{`"I\udfffI".toLocaleLowerCase("az")==="\u0131\udfff\u0131"`, "true"},
		{`"Istanbul".toLocaleLowerCase("tr-TR")`, "ıstanbul"},
		{`"i\u0307".toLocaleUpperCase("en-US")`, "I\u0307"},
	} {
		if got := runJS(t, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}

func TestDurationFormatFields(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`new Intl.DurationFormat("en",{style:"digital"}).resolvedOptions().hoursDisplay`, "always"},
		{`new Intl.DurationFormat("en",{style:"digital",hoursDisplay:"auto"}).format({seconds:2})`, "00:02"},
		{`new Intl.DurationFormat("en",{hours:"numeric",minutesDisplay:"auto",secondsDisplay:"auto",fractionalDigits:0}).format({hours:1,milliseconds:1})`, "1:00:00"},
		{`new Intl.DurationFormat("en",{hours:"numeric",minutesDisplay:"auto",secondsDisplay:"auto"}).format({seconds:0})`, "0"},
		{`new Intl.DurationFormat("en",{style:"digital",minutesDisplay:"auto",secondsDisplay:"auto",hoursDisplay:"auto"}).format({seconds:0})`, ""},
		{`new Intl.DurationFormat("en",{style:"digital"}).format({minutes:-1,nanoseconds:-1})`, "-0:01:00.000000001"},
		{`new Intl.DurationFormat("en",{style:"digital"}).format({seconds:10000000,nanoseconds:1})`, "0:00:10000000.000000001"},
		{`new Intl.DurationFormat("en").formatToParts({hours:3,minutes:2}).map(p=>"source" in p?"wrong":p.unit||"-").join()`, "hour,hour,hour,-,minute,minute,minute"},
		{`new Intl.DurationFormat("en",{style:"digital"}).formatToParts({hours:3,minutes:2}).map(p=>"source" in p?"wrong":p.unit||"-").join()`, "hour,-,minute,-,second"},
		{`[{hours:"numeric",minutes:"long"},{minutes:"2-digit",milliseconds:"short"},{milliseconds:"numeric",millisecondsDisplay:"always"}].every(o=>{try{new Intl.DurationFormat("en",o);return false}catch(e){return e instanceof RangeError}})`, "true"},
	} {
		if got := runJS(t, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}

func TestDurationClockMatchesParts(t *testing.T) {
	got := runJS(t, `
 const values = [
     {hours: 2}, {minutes: -3}, {seconds: 1, nanoseconds: 999},
     {days: -5, hours: -1, milliseconds: -11},
     {seconds: 9007199254740991, milliseconds: 234, microseconds: 567, nanoseconds: 891},
 ];
 ["en", "de", "bn", "fa", "ar-EG", "fi", "zh-u-nu-hanidec"].every(locale =>
     [{style: "digital"}, {style: "digital", hoursDisplay: "auto", fractionalDigits: 7},
      {minutes: "numeric", secondsDisplay: "auto", fractionalDigits: 0}].every(opts => {
         const fmt = new Intl.DurationFormat(locale, opts);
         return values.every(d => fmt.format(d) === fmt.formatToParts(d).map(p => p.value).join(""));
     }))
 `)
	if got != "true" {
		t.Fatal(got)
	}
}

func TestIntlZoneIdentifiers(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`["aSia/kOlkata","Asia/Calcutta","Etc/GMT","eTc/uTc","us/pacific","+0515","-00"].map(timeZone=>new Intl.DateTimeFormat("en",{timeZone}).resolvedOptions().timeZone).join()`, "Asia/Kolkata,Asia/Calcutta,Etc/GMT,Etc/UTC,US/Pacific,+05:15,+00:00"},
		{`(() => {try {new Intl.DateTimeFormat("en",{timeZone:"Europe/İstanbul"})} catch(e){return e.name}})()`, "RangeError"},
		{`["en","de","fr"].every(locale=>{
     const show=timeZone=>new Intl.DateTimeFormat(locale,{timeZone,hour:"numeric",timeZoneName:"long"}).format(1738500000000);
     return show("Asia/Kolkata")===show("Asia/Calcutta")&&show("US/Pacific")===show("America/Los_Angeles");
   })`, "true"},
		{`(() => {const z=Intl.supportedValuesOf("timeZone");return z.includes("UTC")&&z.includes("Etc/GMT+12")&&z.includes("Etc/GMT-14")&&!z.includes("Etc/GMT-0")&&z.every((x,i)=>!i||z[i-1]<x)})()`, "true"},
	} {
		if got := runJS(t, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}

func TestIntlCalendarNames(t *testing.T) {
	got := runJS(t, `
 const calendar = name => new Intl.DateTimeFormat("en",{calendar:name}).resolvedOptions().calendar;
 const supported=Intl.supportedValuesOf("calendar");
 [calendar("ISLAMICC"),calendar("ethiopic-amete-alem"),calendar("ISO8601"),
  supported.includes("islamic-civil"),supported.every(c=>calendar(c)===c)].join()
 `)
	if got != "islamic-civil,ethioaa,iso8601,true,true" {
		t.Fatal(got)
	}
}

func TestIntlSupportedValues(t *testing.T) {
	if got := runJS(t, `
  const codes=Intl.supportedValuesOf("currency");
  const names=new Intl.DisplayNames("en",{type:"currency",fallback:"none"});
  const colls=Intl.supportedValuesOf("collation");
  [codes.includes("ADP"),codes.includes("USD"),codes.includes("XXX"),
    codes.every(s=>typeof names.of(s)==="string"),
    colls.includes("phonebk"),colls.every(collation=>["en","de"].some(
       lang=>new Intl.Collator(lang,{collation}).resolvedOptions().collation===collation))].join()
 `); got != "true,true,false,true,true,true" {
		t.Fatal(got)
	}
	if got := runJS(t, `
  const nt=new Proxy(function(){},{get(t,k){if(k==="prototype")throw "prototype"}});
  try{Reflect.construct(Intl.DisplayNames,[{get length(){throw "locales"}}],nt)}catch(e){e}
 `); got != "prototype" {
		t.Fatal(got)
	}
}

func TestLocaleRegionPreference(t *testing.T) {
	got := runJS(t, `
 const info = l => {
    let loc = new Intl.Locale(l);
    return JSON.stringify([loc.getCalendars(), loc.getHourCycles(), loc.getWeekInfo()]);
 };
 [info("fa-JP-u-sd-inka-rg-thzzzz")===info("fa-TH"),
  info("fa-JP-u-sd-inka")===info("fa-JP"), info("fa-u-sd-inka")===info("fa-IN"),
  info("de-CH-u-rg-inzzzz-extra")===info("de-CH"),
  new Intl.Locale("en",{firstDayOfWeek:0}).getWeekInfo().firstDay,
  new Intl.Locale("en",{firstDayOfWeek:1n}).firstDayOfWeek,
  new Intl.Locale("hi").getNumberingSystems().includes("deva"),
  new Intl.Locale("en-u-nu").getNumberingSystems()[0]===""].join()
 `)
	if got != "true,true,true,true,7,mon,true,true" {
		t.Fatal(got)
	}
}

func TestLocaleTextDirection(t *testing.T) {
	got := runJS(t, `
  ["en","ar","en-Hebr","ar-Latn","ur-Aran","abcdefgh","und-Zyyy","en-Qaaq"].map(tag=>{
    const info=new Intl.Locale(tag).getTextInfo();
    return Object.hasOwn(info,"direction")?String(info.direction):"missing";
  }).join()
 `)
	if got != "ltr,rtl,rtl,ltr,rtl,undefined,undefined,undefined" {
		t.Fatal(got)
	}
}

func TestLocaleTagAliases(t *testing.T) {
	got := runJS(t, `
	 const rejected = f => { try { f() } catch(e) { return e instanceof RangeError } };
	 const tags = ["sgn-GR","hy-arevela","en-aaland","ja-Latn-heploc-hepburn",
		 "de-t-iw-m0-names-k0-qwertz","en-u-ka-yes","en-t-m0-true"];
	 [Intl.getCanonicalLocales(tags).join(),new Intl.Locale("und-Armn-SU",{language:"ru"}),
	  new Intl.Locale("cel-gaulish",{language:"fr"}),
	  rejected(()=>new Intl.Locale("en",{language:"sa-vaidika"})),
	  rejected(()=>new Intl.Locale("de-t-en-emodeng-emodeng")),
	  rejected(()=>new Intl.Locale("en-KR"))].join("|")
	`)
	if got != "gss,hy,en-AX,ja-Latn-alalc97,de-t-he-k0-qwertz-m0-prprname,en-u-ka-yes,en-t-m0-true|ru-Armn-AM|fr|true|true|true" {
		t.Fatal(got)
	}
}

func TestIntlTimePatternPreferences(t *testing.T) {
	got := runJS(t, `
	 const cycle = (locale, options) => new Intl.DateTimeFormat(locale,
	   {...options,timeZone:"UTC"}).resolvedOptions().hourCycle;
	 const time = new Intl.DateTimeFormat("en-US-u-nu-arab",
	   {second:"numeric",fractionalSecondDigits:3,timeZone:"UTC"});
	 [cycle("ja",{hour:"numeric",hour12:true}),cycle("en",{timeStyle:"short",hourCycle:"h11"}),
	  cycle("en",{timeStyle:"medium",hourCycle:"h24"}),time.format(6789)].join()
	`)
	if got != "h11,h11,h24,٦٫٧٨٩" {
		t.Fatal(got)
	}
}

func TestDateRangePartsAndPrecision(t *testing.T) {
	got := runJS(t, `
	 const date = new Intl.DateTimeFormat("en-US",
	   {month:"short",day:"numeric",year:"numeric",timeZone:"UTC"});
	 const time = new Intl.DateTimeFormat("en-US",
	   {minute:"numeric",second:"numeric",fractionalSecondDigits:2,timeZone:"UTC"});
	 const a = Date.UTC(2019,0,3), b = Date.UTC(2019,0,5);
	 [date.formatRangeToParts(a,b).filter(p=>p.source!=="shared")
	       .map(p=>p.value+"="+p.source).join(),
	  time.formatRange(221,228)===time.format(221),
	  time.formatRangeToParts(221,233).filter(p=>p.type==="fractionalSecond")
	       .map(p=>p.value+"="+p.source).join()].join("|")
	`)
	if got != "3=startRange,5=endRange|true|22=startRange,23=endRange" {
		t.Fatal(got)
	}
}

func TestIntlNumberFormattingBounds(t *testing.T) {
	got := runJS(t, `
	  const n = new Intl.NumberFormat("en", {useGrouping:false});
	  const fmt = n.format;
	  const input = new Intl.NumberFormat("en",{style:"unit",unit:"percent"});
	  let read = false, currency = "";
	  try { new Intl.NumberFormat("en",{style:"currency", get unit(){read=true;return "abc"}}) }
	  catch(e) { currency=e.name }
	  const max = new Intl.NumberFormat("en",{style:"currency",currency:"JPY",notation:"engineering"}).resolvedOptions();
	  [fmt("1e309")===fmt(Infinity),fmt("1.79e308")!==fmt(Infinity),
	   fmt("-1e-"+"9".repeat(100)),fmt("0e"+"9".repeat(100)),fmt("0x+1"),fmt("1e+-1"),
	   fmt("\ufeff9007199254740993 "),fmt("\x851"),fmt(10n**310n).length,
	   input.formatToParts(12).at(-1).type,currency,read,max.maximumFractionDigits].join()
	`)
	if got != "true,true,-0,0,NaN,NaN,9007199254740993,NaN,311,unit,TypeError,false,3" {
		t.Fatal(got)
	}
}

func TestIntlPluralNumericInputs(t *testing.T) {
	got := runJS(t, `
	  const fr = new Intl.PluralRules("fr",{notation:"compact",compactDisplay:"long"});
	  const en = new Intl.PluralRules("en",{maximumFractionDigits:0,roundingMode:"ceil"});
	  const ru = new Intl.PluralRules("ru");
	  [fr.resolvedOptions().compactDisplay,fr.select(1500000),fr.select(1n),
	   en.select("1.0000000000000001"),en.select("-1.0000000000000001"),
	   ru.select(100000000000000000001n),ru.selectRange(1n,2)===ru.selectRange(1,2)].join()
	`)
	if got != "long,many,one,other,one,one,true" {
		t.Fatal(got)
	}
}

func TestJapaneseEraReform(t *testing.T) {
	got := runJS(t, `
	  const dtf = calendar => new Intl.DateTimeFormat("en",
	    {calendar,era:"long",year:"numeric",timeZone:"UTC"});
	  const gregorian = dtf("gregory"), japanese = dtf("japanese");
	  const parts = (f,d) => f.formatToParts(d)
	    .filter(p=>p.type==="era"||p.type==="year").map(p=>p.value).join(" ");
	  const before = [-100,1850,1872].every(y => {
	    const d = Date.UTC(y,11,31);
	    return parts(japanese,d)===parts(gregorian,d)
	  });
	  [before,parts(japanese,Date.UTC(1873,0,1)),parts(japanese,Date.UTC(2019,4,1))].join()
	`)
	if got != "true,6 Meiji,1 Reiwa" {
		t.Fatal(got)
	}
}
