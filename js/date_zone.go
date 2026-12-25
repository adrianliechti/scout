package js

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// SetTimeZone sets the local time zone for Date, Temporal.Now and Intl
// in every realm of the runtime. Use nil for the process's time.Local.
func (r *Runtime) SetTimeZone(loc *time.Location) { r.tz = loc }

// TimeZone returns the runtime's local time zone.
func (r *Runtime) TimeZone() *time.Location { return r.zone() }

// TimeZoneName returns the IANA name of the runtime's local time zone, as
// Intl.DateTimeFormat().resolvedOptions().timeZone reports it.
func (r *Runtime) TimeZoneName() string { return zoneNameOf(r.zone()) }

// TimeZoneID returns the identifier V8 reports for loc (nil: time.Local).
func TimeZoneID(loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	return zoneNameOf(loc)
}

// zoneNameOf returns the IANA name of loc.
func zoneNameOf(loc *time.Location) string {
	if loc == time.Local {
		localNameOnce.Do(func() { localName = localZoneName() })
		return localName
	}
	return canonicalZone(loc.String())
}

var (
	localNameOnce sync.Once
	localName     string
)

func (r *Runtime) zone() *time.Location {
	if r.tz != nil {
		return r.tz
	}
	return time.Local
}

// localZoneName finds the IANA name of time.Local: $TZ, else the target of
// /etc/localtime (…/zoneinfo/Europe/Zurich), else UTC when the offset is 0.
func localZoneName() string {
	if tz, ok := os.LookupEnv("TZ"); ok {
		tz = strings.TrimPrefix(tz, ":")
		if tz == "" {
			return "UTC"
		}
		if !strings.HasPrefix(tz, "/") {
			return canonicalZone(tz)
		}
		if i := strings.Index(tz, "zoneinfo/"); i >= 0 {
			return canonicalZone(tz[i+len("zoneinfo/"):])
		}
	}
	if p, err := filepath.EvalSymlinks("/etc/localtime"); err == nil {
		if i := strings.Index(p, "zoneinfo/"); i >= 0 {
			return canonicalZone(p[i+len("zoneinfo/"):])
		}
	}
	if n := time.Local.String(); n != "Local" && n != "" {
		return canonicalZone(n)
	}
	return "UTC"
}

// CanonicalTimeZone returns the time zone identifier V8 reports for the
// IANA name: the aliases of UTC are "UTC", and zones renamed since ICU
// fixed its identifiers keep the old name (Asia/Kolkata is
// "Asia/Calcutta", Europe/Kyiv "Europe/Kiev").
func CanonicalTimeZone(name string) string { return canonicalZone(name) }

func canonicalZone(name string) string {
	switch name {
	case "Etc/UTC", "Etc/UCT", "UCT", "Etc/Universal", "Universal", "Etc/Zulu", "Zulu", "Etc/GMT", "GMT", "Etc/GMT0",
		"Etc/GMT+0", "Etc/GMT-0", "Etc/Greenwich", "Greenwich", "GMT0", "GMT+0", "GMT-0", "":
		return "UTC"
	}
	if c, ok := icuZoneIDs[name]; ok {
		return c
	}
	return name
}

// icuZoneIDs maps renamed zones and common backward links to the IDs ICU
// (and so V8) reports.
var icuZoneIDs = map[string]string{
	"Asia/Kolkata": "Asia/Calcutta", "Europe/Kyiv": "Europe/Kiev", "Europe/Uzhgorod": "Europe/Kiev",
	"Europe/Zaporozhye": "Europe/Kiev", "Asia/Ho_Chi_Minh": "Asia/Saigon", "Asia/Kathmandu": "Asia/Katmandu",
	"Asia/Yangon": "Asia/Rangoon", "America/Nuuk": "America/Godthab", "Atlantic/Faroe": "Atlantic/Faeroe",
	"Pacific/Chuuk": "Pacific/Truk", "Pacific/Pohnpei": "Pacific/Ponape", "Pacific/Kanton": "Pacific/Enderbury",
	"America/Argentina/Buenos_Aires": "America/Buenos_Aires", "America/Argentina/Cordoba": "America/Cordoba",
	"America/Argentina/Catamarca": "America/Catamarca", "America/Argentina/Jujuy": "America/Jujuy",
	"America/Argentina/Mendoza": "America/Mendoza", "America/Indiana/Indianapolis": "America/Indianapolis",
	"America/Kentucky/Louisville": "America/Louisville", "America/Atikokan": "America/Coral_Harbour",
	"Africa/Asmara": "Africa/Asmera", "Asia/Chongqing": "Asia/Shanghai", "Asia/Chungking": "Asia/Shanghai",
	"Asia/Harbin": "Asia/Shanghai", "PRC": "Asia/Shanghai", "Asia/Tel_Aviv": "Asia/Jerusalem", "Israel": "Asia/Jerusalem",
	"Japan": "Asia/Tokyo", "ROK": "Asia/Seoul", "ROC": "Asia/Taipei", "Singapore": "Asia/Singapore",
	"Hongkong": "Asia/Hong_Kong", "Iran": "Asia/Tehran", "Egypt": "Africa/Cairo", "Libya": "Africa/Tripoli",
	"Turkey": "Europe/Istanbul", "Asia/Istanbul": "Europe/Istanbul", "Poland": "Europe/Warsaw", "Portugal": "Europe/Lisbon",
	"GB": "Europe/London", "Eire": "Europe/Dublin", "Iceland": "Atlantic/Reykjavik", "W-SU": "Europe/Moscow",
	"NZ": "Pacific/Auckland", "Australia/ACT": "Australia/Sydney", "Australia/Canberra": "Australia/Sydney",
	"Australia/NSW": "Australia/Sydney", "Australia/Victoria": "Australia/Melbourne", "Australia/Queensland": "Australia/Brisbane",
	"Australia/South": "Australia/Adelaide", "Australia/North": "Australia/Darwin", "Australia/West": "Australia/Perth",
	"Australia/Tasmania": "Australia/Hobart", "Brazil/East": "America/Sao_Paulo", "Chile/Continental": "America/Santiago",
	"Canada/Atlantic": "America/Halifax", "Canada/Newfoundland": "America/St_Johns", "Canada/Saskatchewan": "America/Regina",
	"Canada/Eastern": "America/Toronto", "Canada/Central": "America/Winnipeg", "Canada/Mountain": "America/Edmonton",
	"Canada/Pacific": "America/Vancouver", "US/Eastern": "America/New_York", "US/Central": "America/Chicago",
	"US/Mountain": "America/Denver", "US/Pacific": "America/Los_Angeles", "US/Alaska": "America/Anchorage",
	"US/Hawaii": "Pacific/Honolulu", "US/Arizona": "America/Phoenix", "US/Michigan": "America/Detroit",
	"US/Aleutian": "America/Adak", "Mexico/General": "America/Mexico_City",
}

// ZoneLongName returns the English metazone name of a zone ("Central
// European Summer Time" when dst), or "" for a zone without one.
func ZoneLongName(zone string, dst bool) string {
	n, ok := zoneNames[canonicalZone(zone)]
	if !ok {
		return ""
	}
	if dst && n[1] != "" {
		return n[1]
	}
	return n[0]
}

// zoneDisplayName is the long name V8 prints in parentheses after
// Date.prototype.toString's offset ("Central European Summer Time"): the
// CLDR metazone name in English, standard or daylight as dst says, else
// the offset as "GMT+05:45".
func zoneDisplayName(zone string, offMin float64, dst bool) string {
	if n, ok := zoneNames[canonicalZone(zone)]; ok {
		if dst && n[1] != "" {
			return n[1]
		}
		return n[0]
	}
	sign := "+"
	if offMin < 0 {
		sign, offMin = "-", -offMin
	}
	return "GMT" + sign + pad(float64(int(offMin)/60), 2) + ":" + pad(float64(int(offMin)%60), 2)
}

// zoneNames maps IANA zones to their English metazone names (standard,
// daylight) for the common zones.
var zoneNames = func() map[string][2]string {
	m := map[string][2]string{}
	add := func(std, dst string, zones ...string) {
		for _, z := range zones {
			m[z] = [2]string{std, dst}
		}
	}
	add("Coordinated Universal Time", "", "UTC")
	add("Greenwich Mean Time", "British Summer Time", "Europe/London", "Europe/Belfast", "Europe/Guernsey", "Europe/Isle_of_Man", "Europe/Jersey", "GB")
	add("Greenwich Mean Time", "Irish Standard Time", "Europe/Dublin", "Eire")
	add("Greenwich Mean Time", "", "Africa/Abidjan", "Africa/Accra", "Africa/Bamako", "Africa/Banjul", "Africa/Conakry", "Africa/Dakar",
		"Africa/Freetown", "Africa/Lome", "Africa/Monrovia", "Africa/Nouakchott", "Africa/Ouagadougou", "Atlantic/Reykjavik", "Iceland")
	add("Western European Standard Time", "Western European Summer Time", "Europe/Lisbon", "Portugal", "Atlantic/Canary", "Atlantic/Madeira", "Atlantic/Faroe", "Atlantic/Faeroe")
	add("Central European Standard Time", "Central European Summer Time", "Europe/Amsterdam", "Europe/Andorra", "Europe/Belgrade",
		"Europe/Berlin", "Europe/Bratislava", "Europe/Brussels", "Europe/Budapest", "Europe/Busingen", "Europe/Copenhagen",
		"Europe/Gibraltar", "Europe/Ljubljana", "Europe/Luxembourg", "Europe/Madrid", "Europe/Malta", "Europe/Monaco", "Europe/Oslo",
		"Europe/Paris", "Europe/Podgorica", "Europe/Prague", "Europe/Rome", "Europe/San_Marino", "Europe/Sarajevo", "Europe/Skopje",
		"Europe/Stockholm", "Europe/Tirane", "Europe/Vaduz", "Europe/Vatican", "Europe/Vienna", "Europe/Warsaw", "Europe/Zagreb",
		"Europe/Zurich", "Africa/Ceuta", "Arctic/Longyearbyen", "Poland", "CET", "MET")
	add("Central European Standard Time", "", "Africa/Algiers", "Africa/Tunis")
	add("Eastern European Standard Time", "Eastern European Summer Time", "Europe/Athens", "Europe/Bucharest", "Europe/Chisinau",
		"Europe/Helsinki", "Europe/Kiev", "Europe/Kyiv", "Europe/Mariehamn", "Europe/Riga", "Europe/Sofia", "Europe/Tallinn",
		"Europe/Vilnius", "Asia/Beirut", "Asia/Famagusta", "Asia/Nicosia", "Europe/Nicosia", "Africa/Cairo", "Egypt", "EET")
	add("Eastern European Standard Time", "", "Europe/Kaliningrad", "Africa/Tripoli", "Libya")
	add("Moscow Standard Time", "Moscow Summer Time", "Europe/Moscow", "Europe/Simferopol", "Europe/Kirov", "Europe/Volgograd", "W-SU")
	add("Eastern Standard Time", "Eastern Daylight Time", "America/New_York", "America/Detroit", "America/Toronto", "America/Montreal",
		"America/Nassau", "America/Iqaluit", "America/Indiana/Indianapolis", "America/Indianapolis", "America/Indiana/Marengo",
		"America/Indiana/Petersburg", "America/Indiana/Vevay", "America/Indiana/Vincennes", "America/Indiana/Winamac",
		"America/Kentucky/Louisville", "America/Louisville", "America/Kentucky/Monticello", "America/Port-au-Prince",
		"America/Grand_Turk", "US/Eastern", "US/Michigan", "EST5EDT")
	add("Eastern Standard Time", "", "America/Cancun", "America/Jamaica", "America/Panama", "America/Cayman", "EST")
	add("Central Standard Time", "Central Daylight Time", "America/Chicago", "America/Winnipeg", "America/Indiana/Knox",
		"America/Indiana/Tell_City", "America/Menominee", "America/North_Dakota/Beulah", "America/North_Dakota/Center",
		"America/North_Dakota/New_Salem", "America/Matamoros", "America/Rankin_Inlet", "America/Resolute", "America/Rainy_River",
		"US/Central", "CST6CDT")
	add("Central Standard Time", "", "America/Mexico_City", "America/Monterrey", "America/Merida", "America/Bahia_Banderas",
		"America/Regina", "America/Swift_Current", "America/Guatemala", "America/Belize", "America/Costa_Rica",
		"America/El_Salvador", "America/Tegucigalpa", "America/Managua", "Canada/Saskatchewan")
	add("Mountain Standard Time", "Mountain Daylight Time", "America/Denver", "America/Boise", "America/Edmonton",
		"America/Cambridge_Bay", "America/Inuvik", "America/Ciudad_Juarez", "America/Yellowknife", "US/Mountain", "MST7MDT")
	add("Mountain Standard Time", "", "America/Phoenix", "America/Hermosillo", "America/Creston", "America/Dawson_Creek",
		"America/Fort_Nelson", "US/Arizona", "MST")
	add("Pacific Standard Time", "Pacific Daylight Time", "America/Los_Angeles", "America/Vancouver", "America/Tijuana",
		"US/Pacific", "PST8PDT")
	add("Alaska Standard Time", "Alaska Daylight Time", "America/Anchorage", "America/Juneau", "America/Sitka", "America/Yakutat",
		"America/Nome", "America/Metlakatla", "US/Alaska")
	add("Hawaii-Aleutian Standard Time", "", "Pacific/Honolulu", "US/Hawaii", "HST")
	add("Hawaii-Aleutian Standard Time", "Hawaii-Aleutian Daylight Time", "America/Adak", "US/Aleutian")
	add("Atlantic Standard Time", "Atlantic Daylight Time", "America/Halifax", "America/Glace_Bay", "America/Moncton",
		"America/Goose_Bay", "Atlantic/Bermuda", "America/Thule", "Canada/Atlantic")
	add("Atlantic Standard Time", "", "America/Puerto_Rico", "America/Santo_Domingo", "America/Barbados", "America/Martinique",
		"America/Port_of_Spain", "America/Curacao", "America/Aruba")
	add("Newfoundland Standard Time", "Newfoundland Daylight Time", "America/St_Johns", "Canada/Newfoundland")
	add("Brasilia Standard Time", "", "America/Sao_Paulo", "America/Bahia", "America/Fortaleza", "America/Recife", "America/Belem", "Brazil/East")
	add("Argentina Standard Time", "", "America/Argentina/Buenos_Aires", "America/Buenos_Aires", "America/Argentina/Cordoba", "America/Cordoba")
	add("Colombia Standard Time", "", "America/Bogota")
	add("Peru Standard Time", "", "America/Lima")
	add("Chile Standard Time", "Chile Summer Time", "America/Santiago", "Chile/Continental")
	add("Venezuela Time", "", "America/Caracas")
	add("Japan Standard Time", "", "Asia/Tokyo", "Japan")
	add("Korean Standard Time", "", "Asia/Seoul", "ROK")
	add("China Standard Time", "", "Asia/Shanghai", "Asia/Chongqing", "Asia/Chungking", "Asia/Harbin", "Asia/Macau", "Asia/Macao", "PRC")
	add("Hong Kong Standard Time", "", "Asia/Hong_Kong", "Hongkong")
	add("Taipei Standard Time", "", "Asia/Taipei", "ROC")
	add("Singapore Standard Time", "", "Asia/Singapore", "Singapore")
	add("India Standard Time", "", "Asia/Kolkata", "Asia/Calcutta")
	add("Gulf Standard Time", "", "Asia/Dubai", "Asia/Muscat")
	add("Pakistan Standard Time", "", "Asia/Karachi")
	add("Bangladesh Standard Time", "", "Asia/Dhaka")
	add("Indochina Time", "", "Asia/Bangkok", "Asia/Ho_Chi_Minh", "Asia/Saigon", "Asia/Phnom_Penh", "Asia/Vientiane")
	add("Western Indonesia Time", "", "Asia/Jakarta", "Asia/Pontianak")
	add("Philippine Standard Time", "", "Asia/Manila")
	add("Malaysia Time", "", "Asia/Kuala_Lumpur", "Asia/Kuching")
	add("Israel Standard Time", "Israel Daylight Time", "Asia/Jerusalem", "Asia/Tel_Aviv", "Israel")
	add("Iran Standard Time", "", "Asia/Tehran", "Iran")
	add("Arabian Standard Time", "", "Asia/Riyadh", "Asia/Baghdad", "Asia/Kuwait", "Asia/Qatar", "Asia/Bahrain", "Asia/Aden")
	add("Nepal Time", "", "Asia/Kathmandu", "Asia/Katmandu")
	add("Myanmar Time", "", "Asia/Yangon", "Asia/Rangoon")
	add("Australian Eastern Standard Time", "Australian Eastern Daylight Time", "Australia/Sydney", "Australia/Melbourne",
		"Australia/Hobart", "Australia/Canberra", "Australia/ACT", "Australia/NSW", "Australia/Victoria", "Australia/Tasmania", "Australia/Currie")
	add("Australian Eastern Standard Time", "", "Australia/Brisbane", "Australia/Lindeman", "Australia/Queensland")
	add("Australian Central Standard Time", "Australian Central Daylight Time", "Australia/Adelaide", "Australia/Broken_Hill", "Australia/South")
	add("Australian Central Standard Time", "", "Australia/Darwin", "Australia/North")
	add("Australian Western Standard Time", "", "Australia/Perth", "Australia/West")
	add("New Zealand Standard Time", "New Zealand Daylight Time", "Pacific/Auckland", "NZ")
	add("South Africa Standard Time", "", "Africa/Johannesburg", "Africa/Maseru", "Africa/Mbabane")
	add("West Africa Standard Time", "", "Africa/Lagos", "Africa/Kinshasa", "Africa/Luanda", "Africa/Douala", "Africa/Libreville",
		"Africa/Malabo", "Africa/Niamey", "Africa/Porto-Novo", "Africa/Brazzaville", "Africa/Bangui", "Africa/Ndjamena")
	add("East Africa Time", "", "Africa/Nairobi", "Africa/Addis_Ababa", "Africa/Dar_es_Salaam", "Africa/Kampala",
		"Africa/Mogadishu", "Africa/Djibouti", "Africa/Asmara", "Indian/Antananarivo", "Indian/Comoro", "Indian/Mayotte")
	add("Central Africa Time", "", "Africa/Maputo", "Africa/Harare", "Africa/Lusaka", "Africa/Lubumbashi", "Africa/Blantyre",
		"Africa/Bujumbura", "Africa/Gaborone", "Africa/Kigali", "Africa/Windhoek", "Africa/Juba", "Africa/Khartoum")
	return m
}()
