package settings

import (
	"context"
	"database/sql"
	"errors"

	"peerloom/internal/logo"
)

// Exchange is how the exchange describes itself in exports, pages and mail.
type Exchange struct {
	SiteName     string `json:"siteName"`
	LegalName    string `json:"legalName"`
	OrgName      string `json:"orgName"`
	City         string `json:"city"`
	Country      string `json:"country"`
	Website      string `json:"website"`
	TimeZone     string `json:"timeZone"`
	Language     string `json:"language"` // of letters and mail where nobody chose another
	SupportEmail string `json:"supportEmail"`
	SupportPhone string `json:"supportPhone"`
	SupportHours string `json:"supportHours"`
	BillingEmail string `json:"billingEmail"`
	BillingPhone string `json:"billingPhone"`
	BillingHours string `json:"billingHours"`
}

// LogoKey is the row that holds the logo of the exchange with its picture. Only
// the two functions for it in internal/api write it.
const LogoKey = "exchange.logo"

// ExchangeLogo finds the logo that stands above the pages for visitors, or nil.
func ExchangeLogo(ctx context.Context, q Queryer) (*logo.Shown, error) {
	var l logo.Shown
	err := q.QueryRowContext(ctx, `SELECT '/logos/exchange/' || (value ->> '$.file'), value ->> '$.width', value ->> '$.height', value ->> '$.backdrop' FROM settings WHERE key = ? AND value ->> '$.file' <> ''`, LogoKey).Scan(&l.URL, &l.Width, &l.Height, &l.Backdrop)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &l, err
}

// Language is the language of the exchange in a query.
const Language = `coalesce((SELECT json_extract(value, '$.language') FROM settings WHERE key = 'exchange'), 'en')`

// ReadExchange falls back to the exchange's own member record for names, so a
// fresh installation already introduces itself correctly. Once somebody has
// named the site, that name also stands for the other two: whoever renames the
// exchange in one field must not find the old name on letters.
func ReadExchange(ctx context.Context, q Queryer) (Exchange, error) {
	var x Exchange
	if err := Read(ctx, q, "exchange", &x); err != nil {
		return x, err
	}
	var name, short, site string
	err := q.QueryRowContext(ctx, `SELECT name, display_name, coalesce(website,'') FROM members WHERE kind = 'internal' ORDER BY id LIMIT 1`).Scan(&name, &short, &site)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return x, err
	}
	if x.SiteName != "" {
		name = x.SiteName
	}
	for field, fallback := range map[*string]string{&x.SiteName: short, &x.LegalName: name, &x.OrgName: name, &x.Website: site} {
		if *field == "" {
			*field = fallback
		}
	}
	return x, nil
}
