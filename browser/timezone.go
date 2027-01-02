package browser

import (
	"fmt"
	"time"
	_ "time/tzdata" // time zones work without the host's zoneinfo (Windows)

	"github.com/adrianliechti/scout/js"
)

// SetTimeZone makes the page see the IANA time zone name (Date, Intl), as
// CDP's Emulation.setTimezoneOverride does; "" restores Options.TimeZone.
func (p *Page) SetTimeZone(name string) error {
	var loc *time.Location
	if name != "" {
		l, err := loadZone(name)
		if err != nil {
			return err
		}
		loc = l
	}
	return p.Do(func(*Context) {
		p.cfgMu.Lock()
		p.timeZone = loc
		p.cfgMu.Unlock()
		p.takeZone()
		p.eachWorker(func(w *Page) { w.post(w.takeZone) })
	})
}

// takeZone gives the page's scripts its time zone.
func (p *Page) takeZone() {
	if p.rt != nil {
		p.rt.SetTimeZone(p.zone())
	}
}

// TimeZone returns the identifier of the time zone the page sees.
func (p *Page) TimeZone() string {
	var name string
	_ = p.Do(func(*Context) { name = js.TimeZoneID(p.zone()) })
	return name
}

// zone is the page's time zone: the emulated one, else Options.TimeZone,
// else nil (the host's).
func (p *Page) zone() *time.Location {
	p = p.tab()
	p.cfgMu.Lock()
	zone := p.timeZone
	p.cfgMu.Unlock()
	if zone != nil {
		return zone
	}
	if p.b.opts.TimeZone != "" {
		if l, err := loadZone(p.b.opts.TimeZone); err == nil {
			return l
		}
	}
	return nil
}

// loadZone loads an IANA zone or a UTC offset ("+05:30", as WebDriver
// BiDi allows); "UTC" and its aliases are UTC.
func loadZone(name string) (*time.Location, error) {
	if js.CanonicalTimeZone(name) == "UTC" {
		return time.UTC, nil
	}
	if len(name) == 6 && (name[0] == '+' || name[0] == '-') && name[3] == ':' {
		var h, m int
		if _, err := fmt.Sscanf(name[1:], "%2d:%2d", &h, &m); err == nil && h <= 23 && m <= 59 {
			off := (h*60 + m) * 60
			if name[0] == '-' {
				off = -off
			}
			return time.FixedZone(name, off), nil
		}
	}
	l, err := time.LoadLocation(name)
	if err != nil || name == "Local" {
		return nil, fmt.Errorf("invalid time zone %q", name)
	}
	return l, nil
}

// CheckTimeZone reports whether name is a time zone Options.TimeZone and
// SetTimeZone accept.
func CheckTimeZone(name string) error {
	if name == "" {
		return nil
	}
	_, err := loadZone(name)
	return err
}
