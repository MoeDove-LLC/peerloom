package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"image/png"
	"net/http"
	"net/url"
	"strings"

	"github.com/boombuler/barcode"
	"github.com/boombuler/barcode/qr"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
)

// peopleSealTOTP names the place identity opens the secret from at sign-in.
func peopleSealTOTP(user int64) string { return fmt.Sprintf("totp:%d", user) }

// peopleBeginSecondFactor makes a secret and shows it, this once, as a QR code
// and as text. Sign-in does not ask for codes until one has been entered.
func (a *API) peopleBeginSecondFactor(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Password string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	me := identity.From(ctx)
	if err := a.ID.ConfirmPassword(ctx, me, in.Password); err != nil {
		return err
	}
	secret, err := identity.NewSecret()
	if err != nil {
		return err
	}
	n, err := peopleAffected(a.DB.ExecContext(ctx, `INSERT INTO totp (user_id, secret_enc, enabled) VALUES (?1, ?2, 0) ON CONFLICT (user_id) DO UPDATE SET secret_enc = ?2, last_step = 0, failures = 0 WHERE enabled = 0`,
		me.UserID, a.Box.Seal(peopleSealTOTP(me.UserID), secret)))
	if err != nil {
		return err
	}
	if n == 0 {
		return &httpx.Error{Status: 409, Code: "second_factor_on", Message: "Two-step sign-in is on already. Turn it off first to use another device"}
	}
	site, err := a.peopleSite(ctx, a.DB)
	if err != nil {
		return err
	}
	uri := peopleOTPAuth(site, me.Username, secret)
	picture, err := peopleQR(uri)
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]string{"secret": secret, "uri": uri, "image": picture})
}

// peopleOTPAuth names the account by username: people with several accounts
// often use one mail address for all of them.
func peopleOTPAuth(site, username, secret string) string {
	site = strings.ReplaceAll(site, ":", " ") // the format uses it as a separator
	q := url.Values{"secret": {secret}, "issuer": {site}, "algorithm": {"SHA1"}, "digits": {"6"}, "period": {"30"}}
	// Some apps show a plus sign where the standard library writes a space.
	return "otpauth://totp/" + url.PathEscape(site) + ":" + url.PathEscape(username) + "?" + strings.ReplaceAll(q.Encode(), "+", "%20")
}

func peopleQR(uri string) (string, error) {
	code, err := qr.Encode(uri, qr.M, qr.Auto)
	if err != nil {
		return "", err
	}
	img, err := barcode.Scale(code, 320, 320)
	if err != nil {
		return "", err
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes()), nil
}

func (a *API) peopleEnableSecondFactor(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Code string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	me := identity.From(ctx)
	restart := &httpx.Error{Status: 409, Code: "setup_restart", Message: "Start the set-up again"}
	var codes []string
	var refused error
	_, err := a.peopleChange(ctx, "second_factor_on", func(tx *sql.Tx, id int64) error {
		var sealed string
		var failures int
		err := tx.QueryRowContext(ctx, `SELECT secret_enc, failures FROM totp WHERE user_id = ? AND enabled = 0`, id).Scan(&sealed, &failures)
		if errors.Is(err, sql.ErrNoRows) {
			return restart
		}
		if err != nil {
			return err
		}
		secret, err := a.Box.Open(peopleSealTOTP(id), sealed)
		if err != nil {
			return err
		}
		at := identity.MatchCode(secret, in.Code, a.peopleNow(), 0)
		if at == 0 {
			refused = httpx.Invalid(map[string]string{"code": "bad_code"})
			return refused
		}
		if _, err := tx.ExecContext(ctx, `UPDATE totp SET enabled = 1, last_step = ?, failures = 0 WHERE user_id = ?`, at, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET second_factor = digest = ? WHERE user_id = ? AND actor_id IS NULL`, me.SessionDigest(), id); err != nil {
			return err
		}
		if codes, err = peopleStoreRecoveryCodes(ctx, tx, id); err != nil {
			return err
		}
		return a.peopleNotice(ctx, tx, id, "totp-on", nil)
	})
	if err != nil && err == refused {
		// Counted apart from the change, which was rolled back. The fifth
		// wrong code throws the secret away.
		if _, err := a.DB.ExecContext(ctx, `UPDATE totp SET failures = failures + 1 WHERE user_id = ? AND enabled = 0`, me.UserID); err != nil {
			return err
		}
		n, err := peopleAffected(a.DB.ExecContext(ctx, `DELETE FROM totp WHERE user_id = ? AND enabled = 0 AND failures >= ?`, me.UserID, identity.MaxFailures))
		if err != nil {
			return err
		}
		if n > 0 {
			return restart
		}
		return refused
	}
	if err != nil {
		return err
	}
	a.post().Soon()
	return httpx.JSON(w, 200, map[string]any{"codes": codes})
}

func peopleStoreRecoveryCodes(ctx context.Context, tx *sql.Tx, user int64) ([]string, error) {
	codes, digests, err := identity.NewRecoveryCodes()
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ?`, user); err != nil {
		return nil, err
	}
	for _, d := range digests {
		if _, err := tx.ExecContext(ctx, `INSERT INTO recovery_codes (user_id, digest) VALUES (?,?)`, user, d); err != nil {
			return nil, err
		}
	}
	return codes, nil
}

// peopleRemoveSecondFactor needs the password and a code, so neither a stolen
// password nor an unattended browser is enough.
func (a *API) peopleRemoveSecondFactor(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Password, Code string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	me := identity.From(ctx)
	if strings.TrimSpace(in.Code) == "" {
		return httpx.Invalid(map[string]string{"code": "required"})
	}
	if err := a.ID.ConfirmPassword(ctx, me, in.Password); err != nil {
		return err
	}
	if err := a.ID.ProveSecondFactor(ctx, me, in.Code); err != nil {
		return peopleCodeField(err)
	}
	out, err := a.peopleChange(ctx, "second_factor_off", func(tx *sql.Tx, id int64) error {
		if err := peopleClearSecondFactor(ctx, tx, id); err != nil {
			return err
		}
		return a.peopleNotice(ctx, tx, id, "totp-off", nil)
	})
	if err != nil {
		return err
	}
	a.post().Soon()
	return httpx.JSON(w, 200, out)
}

// peopleCodeField shows a wrong code next to the field it was typed into. The
// 401 used at sign-in would read as "signed out" here.
func peopleCodeField(err error) error {
	var e *httpx.Error
	if errors.As(err, &e) && e.Code == "bad_code" {
		return httpx.Invalid(map[string]string{"code": "bad_code"})
	}
	return err
}

func (a *API) peopleNewRecoveryCodes(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Password string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	if err := a.ID.ConfirmPassword(ctx, identity.From(ctx), in.Password); err != nil {
		return err
	}
	var codes []string
	_, err := a.peopleChange(ctx, "recovery_codes", func(tx *sql.Tx, id int64) error {
		var on bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM totp WHERE user_id = ? AND enabled = 1)`, id).Scan(&on); err != nil {
			return err
		}
		if !on {
			return &httpx.Error{Status: 409, Code: "second_factor_off", Message: "Turn on two-step sign-in first"}
		}
		var err error
		codes, err = peopleStoreRecoveryCodes(ctx, tx, id)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, 200, map[string]any{"codes": codes})
}

// peopleRecoverySignIn finishes a sign-in with a recovery code in place of the
// authenticator. A session that waits for nothing does not spend a code.
func (a *API) peopleRecoverySignIn(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Code string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	p := identity.From(ctx)
	if p == nil {
		return identity.ErrSignedOut
	}
	if !p.Pending {
		return httpx.JSON(w, 200, map[string]any{"principal": p})
	}
	left, err := a.ID.UseRecoveryCode(ctx, p, in.Code)
	if err != nil {
		return err
	}
	if err := a.tx(ctx, func(tx *sql.Tx) error {
		if err := a.peopleNotice(ctx, tx, p.UserID, "recovery", map[string]any{"When": a.peopleWhen(), "IP": a.ID.ClientIP(r), "Left": left}); err != nil {
			return err
		}
		return audit(ctx, tx, "recovery_code_used", "user", p.UserID, p.MemberID, p.Username, nil, map[string]int{"left": left})
	}); err != nil {
		return err
	}
	a.post().Soon()
	done := *p
	done.Pending, done.Locked = false, false
	return httpx.JSON(w, 200, map[string]any{"principal": done, "recoveryLeft": left})
}
