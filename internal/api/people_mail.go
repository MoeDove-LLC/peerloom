package api

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"text/template"
	"time"

	"peerloom/internal/httpx"
	"peerloom/internal/identity"
	"peerloom/internal/mail"
	"peerloom/internal/outbox"
	"peerloom/internal/settings"
)

// Each text starts with its subject line. Site and URL are always available.
var peopleTexts = map[string]map[string]string{
	"access": {
		"en": `Your account at {{.Site}}
An account has been set up for you at {{.Site}}{{if .Member}} for {{.Member}}{{end}}.

Username: {{.Username}}

Choose a password here to start. The link works once, for {{.Days}} days:
{{.Link}}

If it has expired, ask for a new one at {{.URL}}/password/forgot`,
		"zh": `{{.Site}} 账号
{{.Site}} 已为你开通账号{{if .Member}}，所属会员：{{.Member}}{{end}}。

用户名：{{.Username}}

请先打开下面的链接设置密码。链接只能使用一次，{{.Days}} 天内有效：
{{.Link}}

如果链接已过期，可以在这里重新获取：{{.URL}}/password/forgot`,
	},
	"renew": {
		"en": `Choose a {{if .HasPassword}}new {{end}}password at {{.Site}}
{{if .By}}{{.By}}{{else}}The exchange{{end}} sent you a link for choosing a {{if .HasPassword}}new {{end}}password for your account {{.Username}} at {{.Site}}.{{if .HasPassword}} Your current one works until then.{{end}}

The link works once, for {{.Days}} days:
{{.Link}}

If you do not need a {{if .HasPassword}}new {{end}}password, ignore this message and nothing changes.`,
		"zh": `设置 {{.Site}} 的{{if .HasPassword}}新{{end}}密码
{{if .By}}{{.By}} {{else}}交换中心{{end}}给你发送了一个链接，用来为你在 {{.Site}} 的账号 {{.Username}} 设置{{if .HasPassword}}新密码。在此之前，现有密码仍然有效{{else}}密码{{end}}。

链接只能使用一次，{{.Days}} 天内有效：
{{.Link}}

如果不需要{{if .HasPassword}}更换{{else}}设置{{end}}密码，不用理会这封邮件，不会有任何变化。`,
	},
	"added": {
		"en": `You now have access to {{.Member}}
Your account {{.Username}} at {{.Site}} can now also be used for {{.Member}}.

After signing in, switch between members on your account page:
{{.URL}}/account`,
		"zh": `你的账号已关联 {{.Member}}
你在 {{.Site}} 的账号 {{.Username}} 现在也可以管理 {{.Member}}。

登录后可以在账号页面切换会员：
{{.URL}}/account`,
	},
	"invite": {
		"en": `Invitation to join {{.Member}} at {{.Site}}
{{if .Inviter}}{{.Inviter}} invites you to join {{.Member}} at {{.Site}}{{else}}{{.Site}} invites you to join {{.Member}}{{end}}.

Open this link to accept. It works for {{.Days}} days:
{{.Link}}

You can use an account you already have, or create one. If you do not expect this message, ignore it and nothing happens.`,
		"zh": `邀请你加入 {{.Member}}（{{.Site}}）
{{if .Inviter}}{{.Inviter}} 邀请你在 {{.Site}} 加入 {{.Member}}{{else}}{{.Site}} 邀请你加入 {{.Member}}{{end}}。

打开下面的链接接受邀请，{{.Days}} 天内有效：
{{.Link}}

可以使用已有的账号，也可以新建一个。如果你不清楚这封邮件的来由，不用理会，不会有任何影响。`,
	},
	"reset": {
		"en": `Reset your password at {{.Site}}
Someone asked for a new password for this address.
{{range .Accounts}}
Username: {{.Username}}
{{.Link}}
{{end}}
Each link works once, for {{.Hours}} hours. If you did not ask for this, ignore it and nothing changes.`,
		"zh": `重置 {{.Site}} 的密码
有人为这个邮箱申请了重置密码。
{{range .Accounts}}
用户名：{{.Username}}
{{.Link}}
{{end}}
每个链接只能使用一次，{{.Hours}} 小时内有效。如果不是你本人操作，不用理会，不会有任何变化。`,
	},
	"weak": {
		"en": `Choose a new password
You tried to sign in to {{.Site}} with the password that your account {{.Username}} had on the earlier platform. It is right, but it does not meet the rules here, so you need a new one. Choose it here. The link works once, for {{.Hours}} hours:
{{.Link}}

If you did not try to sign in just now, somebody else knows that password. Change it wherever else you use it.`,
		"zh": `请设置新密码
你刚才用旧平台的密码登录 {{.Site}} 的账号 {{.Username}}。密码输入正确，但不符合这里的要求，需要换一个新的。请打开下面的链接设置，链接只能使用一次，{{.Hours}} 小时内有效：
{{.Link}}

如果刚才不是你在登录，说明有人知道这个密码。如果还在别处使用，请一并更换。`,
	},
	"password": {
		"en": `A new password was set
A new password was set for your account {{.Username}} at {{.Site}} on {{.When}} from {{.IP}}. Every other device has been signed out. API keys still work.

If this was not you, ask for a new password now and tell the exchange:
{{.URL}}/password/forgot`,
		"zh": `已设置新密码
你在 {{.Site}} 的账号 {{.Username}} 于 {{.When}} 设置了新密码，来源地址 {{.IP}}。其他设备已全部退出登录，API 密钥仍然有效。

如果不是你本人操作，请立即重置密码并联系交换中心：
{{.URL}}/password/forgot`,
	},
	"confirm": {
		"en": `Confirm your new address
Open this link to use this address for your account {{.Username}} at {{.Site}}. It works once, for {{.Hours}} hours:
{{.Link}}

Until then the old address stays in use. If you did not ask for this, ignore it.`,
		"zh": `确认新的邮箱地址
打开下面的链接，把这个邮箱用于你在 {{.Site}} 的账号 {{.Username}}。链接只能使用一次，{{.Hours}} 小时内有效：
{{.Link}}

确认之前仍使用原来的邮箱。如果不是你本人操作，不用理会。`,
	},
	"moving": {
		"en": `Another address for your account
Somebody who is signed in to your account {{.Username}} at {{.Site}}{{if .HasPassword}} and knows its password{{end}} asked to use another mail address for it. A link was sent there. It works for {{.Hours}} hours, and until somebody opens it nothing changes.

If this was you, nothing needs to be done here. If not, choose a {{if .HasPassword}}new {{end}}password now. That also cancels the change and signs everybody out:
{{.URL}}/password/forgot`,
		"zh": `有人要更换账号邮箱
有人登录了你在 {{.Site}} 的账号 {{.Username}}，{{if .HasPassword}}验证密码后{{end}}申请改用另一个邮箱。确认链接已发到那个邮箱，{{.Hours}} 小时内有效；对方打开链接之前，一切照旧。

如果是你本人操作，不用理会这封邮件。如果不是，请立即{{if .HasPassword}}重新{{end}}设置密码，这样会取消更换，并让所有设备退出登录：
{{.URL}}/password/forgot`,
	},
	"moved": {
		"en": `Your address was changed
Your account {{.Username}} at {{.Site}} now uses another mail address. Messages will no longer come here.

If you did not expect this, contact the exchange right away.`,
		"zh": `账号邮箱已更换
你在 {{.Site}} 的账号 {{.Username}} 已改用另一个邮箱，今后的邮件不再发到这里。

如果这不是你预期的变更，请立即联系交换中心。`,
	},
	"totp-on": {
		"en": `Two-step sign-in is on
Your account {{.Username}} at {{.Site}} now asks for a code from your authenticator app. Keep your recovery codes somewhere safe.

If this was not you, contact the exchange right away.`,
		"zh": `已开启两步验证
你在 {{.Site}} 的账号 {{.Username}} 登录时需要输入验证器应用里的验证码。请妥善保存恢复码。

如果不是你本人操作，请立即联系交换中心。`,
	},
	"totp-off": {
		"en": `Two-step sign-in is off
Your account {{.Username}} at {{.Site}} no longer asks for a code when you sign in.

If you did not expect this, change your password and contact the exchange.`,
		"zh": `已关闭两步验证
你在 {{.Site}} 的账号 {{.Username}} 登录时不再需要验证码。

如果这不是你预期的变更，请修改密码并联系交换中心。`,
	},
	"peeringdb-on": {
		"en": `Your account is connected to PeeringDB
An account at PeeringDB can now sign in to your account {{.Username}} at {{.Site}}. Neither your password nor a code is asked for then.

If this was not you, disconnect PeeringDB and change your password:
{{.URL}}/account/security`,
		"zh": `账号已关联 PeeringDB
现在可以用一个 PeeringDB 账号登录你在 {{.Site}} 的账号 {{.Username}}，登录时不需要密码，也不需要验证码。

如果不是你本人操作，请解除关联并修改密码：
{{.URL}}/account/security`,
	},
	"recovery": {
		"en": `A recovery code was used
Someone signed in to your account {{.Username}} at {{.Site}} with a recovery code on {{.When}} from {{.IP}}. Codes left: {{.Left}}.

If this was not you, change your password and make new recovery codes:
{{.URL}}/account/security`,
		"zh": `恢复码已被使用
{{.When}}，有人在 {{.IP}} 使用恢复码登录了你在 {{.Site}} 的账号 {{.Username}}。剩余恢复码：{{.Left}} 个。

如果不是你本人操作，请修改密码并重新生成恢复码：
{{.URL}}/account/security`,
	},
	"blocked": {
		"en": `Sign-in paused for your account
There were several wrong passwords for your account {{.Username}} at {{.Site}}. Sign-in is paused for up to 15 minutes and then works again by itself.

If it was not you, make sure your password is used nowhere else. You can choose a new one here:
{{.URL}}/password/forgot`,
		"zh": `账号登录已暂停
你在 {{.Site}} 的账号 {{.Username}} 多次输错密码，登录暂停最长 15 分钟，之后自动恢复。

如果不是你本人操作，请确认没有在别处使用同一个密码。可以在这里换一个：
{{.URL}}/password/forgot`,
	},
	"locked": {
		"en": `Your account needs unlocking
Several wrong codes were entered for your account {{.Username}} at {{.Site}}, so codes from the authenticator app are no longer accepted.

You can still sign in with a recovery code. Without one, ask {{if .Helpers}}{{.Helpers}} or {{end}}the exchange to unlock the account.

The password was entered correctly before the codes. If that was not you, change it now:
{{.URL}}/password/forgot`,
		"zh": `账号需要解锁
你在 {{.Site}} 的账号 {{.Username}} 多次输错验证码，暂时不再接受验证器应用的验证码。

仍然可以用恢复码登录。如果没有恢复码，请联系{{if .Helpers}} {{.Helpers}} 或{{end}}交换中心解锁。

输入验证码之前，密码已经验证通过。如果不是你本人操作，请立即修改密码：
{{.URL}}/password/forgot`,
	},
	"keys": {
		"en": `API keys about to expire
These API keys of your account {{.Username}} at {{.Site}} will soon stop working:
{{range .Keys}}
{{.Description}} ({{.Member}}), last day {{.LastDay}}{{end}}

Create new ones in time and replace them in your scripts:
{{.URL}}/account/api-keys`,
		"zh": `API 密钥即将过期
你在 {{.Site}} 的账号 {{.Username}} 有以下 API 密钥即将失效：
{{range .Keys}}
{{.Description}}（{{.Member}}），最后有效日 {{.LastDay}}{{end}}

请及时新建密钥并在脚本中替换：
{{.URL}}/account/api-keys`,
	},
	"test": {
		"en": `Test message from {{.Site}}
Mail from {{.Site}} works. Nothing else needs to be done.`,
		"zh": `{{.Site}} 测试邮件
{{.Site}} 的邮件功能正常，不需要其他操作。`,
	},
}

// peopleSets are all built-in letters. An exchange can replace each, see templateMails.
var peopleSets = []map[string]map[string]string{peopleTexts, postTexts, accessTexts, reportTexts}

// peopleClosing stands below every letter.
const peopleClosing = "\n\n-- \n{{.Site}}\n{{.URL}}\n"

var peopleTemplates = func() map[string]*template.Template {
	out := map[string]*template.Template{}
	for _, set := range peopleSets {
		for kind, texts := range set {
			for lang, text := range texts {
				out[kind+"."+lang] = template.Must(template.New(kind).Option("missingkey=error").Parse(text + peopleClosing))
			}
		}
	}
	return out
}()

// peopleLetter is one message to one person, in their language.
type peopleLetter struct {
	To, Language, Kind string
	Data               map[string]any
	Links              []outbox.Link // one-time links in the text
	Life               time.Duration // of the news or the link, zero when it stays true
	Member             int64
}

func (a *API) peopleSite(ctx context.Context, q peopleQuerier) (string, error) {
	x, err := settings.ReadExchange(ctx, q)
	return cmp.Or(postLine(x.SiteName), "Peerloom"), err
}

func (a *API) peopleCompose(ctx context.Context, q peopleQuerier, l peopleLetter) (mail.Message, error) {
	site, err := a.peopleSite(ctx, q)
	if err != nil {
		return mail.Message{}, err
	}
	t := peopleTemplates[l.Kind+"."+l.Language]
	if t == nil {
		t = peopleTemplates[l.Kind+".en"]
	}
	data := map[string]any{"Site": site, "URL": a.BaseURL}
	for k, v := range l.Data {
		data[k] = v
	}
	if subject, text, ok, err := a.templateMail(ctx, q, l.Kind, l.Language, data); err != nil || ok {
		return mail.Message{To: []string{l.To}, Subject: subject, Text: text}, err
	}
	var b strings.Builder
	if err := t.Execute(&b, data); err != nil {
		return mail.Message{}, err
	}
	subject, text, _ := strings.Cut(b.String(), "\n")
	return mail.Message{To: []string{l.To}, Subject: subject, Text: text}, nil
}

// peopleSend goes past the outbox, for whoever tests the mail settings and
// wants to read the server's answer.
func (a *API) peopleSend(ctx context.Context, l peopleLetter) error {
	if a.Mail == nil {
		return mail.ErrNotConfigured
	}
	m, err := a.peopleCompose(ctx, a.DB, l)
	if err != nil {
		return err
	}
	return a.Mail.Send(ctx, m)
}

// peopleTicket is what is left of a letter once it is in the outbox.
type peopleTicket struct {
	id   int64  // 0 when nothing was stored
	why  string // then "off" or "failed"
	link string
	days int // the link works
}

// peopleQueue puts a letter in the outbox, in the transaction of the change it
// is about. Missing mail settings or a missing address are no reason to undo
// that change; the ticket remembers them.
func (a *API) peopleQueue(ctx context.Context, tx *sql.Tx, l peopleLetter) (t peopleTicket, err error) {
	t.link, _ = l.Data["Link"].(string)
	t.days, _ = l.Data["Days"].(int)
	m, err := a.peopleCompose(ctx, tx, l)
	if err != nil {
		return t, err
	}
	out := outbox.Mail{Kind: l.Kind, To: m.To, Subject: m.Subject, Text: m.Text, Links: l.Links, Life: l.Life, Member: l.Member}
	if len(l.Links) > 0 {
		// A link must not arrive when most of its time is over.
		out.Life = min(l.Life/4, 24*time.Hour)
	}
	if p := identity.From(ctx); p != nil {
		out.By = cmp.Or(p.ActorID, p.UserID)
	}
	switch t.id, err = a.post().Add(ctx, tx, out); {
	case errors.Is(err, mail.ErrNotConfigured):
		t.why = "off"
	case errors.Is(err, outbox.ErrNoAddress):
		t.why = "failed"
	default:
		return t, err
	}
	return t, nil
}

// peopleTell queues a letter whose fate concerns nobody but the outbox page.
// Call post().Soon() once the transaction is through.
func (a *API) peopleTell(ctx context.Context, tx *sql.Tx, l peopleLetter) error {
	_, err := a.peopleQueue(ctx, tx, l)
	return err
}

// post is the outbox that all mail goes through.
func (a *API) post() *outbox.Queue {
	return &outbox.Queue{DB: a.DB, Box: a.Box, Sender: a.Mail, Now: a.peopleNow}
}

// peopleSlots keeps a burst of anonymous requests from piling up work.
var peopleSlots = make(chan struct{}, 4)

func (a *API) peopleLater(what string, fn func(context.Context) error) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		select {
		case peopleSlots <- struct{}{}:
			defer func() { <-peopleSlots }()
		case <-ctx.Done():
			slog.Error("mail not written", "what", what, "err", ctx.Err())
			return
		}
		// The settings page says when no server is set up; the log need not.
		if err := fn(ctx); err != nil && !errors.Is(err, mail.ErrNotConfigured) {
			slog.Error("mail not written", "what", what, "err", err)
		}
	}()
}

// peopleDelivery tells the person who caused a message whether it left. The
// link is handed over only when it did not, and only to operators.
type peopleDelivery struct {
	Mail    string         `json:"mail"` // sent, queued, refused, off or failed
	Link    string         `json:"link,omitempty"`
	Days    int            `json:"days,omitempty"`    // the link works
	Contact *peopleContact `json:"contact,omitempty"` // whom a member can ask for the link when no mail left
}

// peopleWait is how long a person waits for the mail server at most. After
// that the letter counts as queued and goes on by itself.
const peopleWait = 15 * time.Second

// peopleDeliver sends a queued letter now and reports what became of it. Call
// it after the transaction that queued it.
func (a *API) peopleDeliver(ctx context.Context, t peopleTicket) peopleDelivery {
	out := peopleDelivery{Mail: t.why}
	if t.id != 0 {
		out.Mail = "queued"
		boxes, err := a.post().Deliver(ctx, t.id, peopleWait)
		if err != nil {
			slog.ErrorContext(ctx, "outcome of a mail unknown", "mail", t.id, "err", err)
		}
		for _, b := range boxes { // there is one
			switch b.Status {
			case "sent":
				return peopleDelivery{Mail: "sent"}
			case "failed", "cancelled":
				if out.Mail = "failed"; b.Reason == "refused" {
					out.Mail = "refused" // the address is wrong, not the settings
				}
			}
		}
	}
	if identity.From(ctx).Role == identity.Operator {
		out.Link, out.Days = t.link, t.days
	} else if out.Mail == "off" || out.Mail == "failed" {
		contact, err := a.peopleContact(ctx)
		if err != nil {
			slog.ErrorContext(ctx, "support contact not read", "err", err)
		}
		out.Contact = &contact
	}
	return out
}

// Mail server settings --------------------------------------------------------

// MailSettings is the mail server as shown to operators.
type MailSettings struct {
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Security    string `json:"security"`
	Username    string `json:"username"`
	HasPassword bool   `json:"hasPassword"`
	FromName    string `json:"fromName"`
	FromAddress string `json:"fromAddress"`
	Version     int64  `json:"version"` // see fresh
}

func peopleShowMail(c mail.Config) MailSettings {
	return MailSettings{Host: c.Host, Port: c.Port, Security: c.Security, Username: c.Username, HasPassword: c.Password != "", FromName: c.FromName, FromAddress: c.FromAddress}
}

func (a *API) peopleMailSettings(w http.ResponseWriter, r *http.Request) error {
	// Read first: a change in between then gives a version that is too old, and
	// the save is refused instead of undoing it.
	version, err := settingVersion(r.Context(), a.DB, "mail")
	if err != nil {
		return err
	}
	c, err := mail.Load(r.Context(), a.DB, a.Box)
	if errors.Is(err, mail.ErrNotConfigured) {
		site, err := a.peopleSite(r.Context(), a.DB)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, map[string]any{"configured": false, "settings": MailSettings{Port: 587, Security: mail.StartTLS, FromName: site, Version: version}})
	}
	lost := errors.Is(err, mail.ErrPassword)
	if err != nil && !lost {
		return err
	}
	shown := peopleShowMail(c)
	shown.Version = version
	return httpx.JSON(w, 200, map[string]any{"configured": true, "settings": shown, "passwordLost": lost})
}

func (a *API) peopleSaveMailSettings(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Host, Security, Username, FromName, FromAddress string
		Port                                            int
		Password                                        *string // absent keeps the stored one
		Version                                         int64   // see fresh
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	next := mail.Config{Host: strings.ToLower(strings.TrimSpace(in.Host)), Port: in.Port, Security: in.Security, Username: strings.TrimSpace(in.Username), FromName: strings.TrimSpace(in.FromName), FromAddress: strings.TrimSpace(in.FromAddress)}
	ctx := r.Context()
	var version int64
	err := a.tx(ctx, func(tx *sql.Tx) error {
		old, err := mail.Load(ctx, tx, a.Box)
		lost := errors.Is(err, mail.ErrPassword)
		if err != nil && !lost && !errors.Is(err, mail.ErrNotConfigured) {
			return err
		}
		shown := peopleShowMail(old)
		if shown.Version, err = settingVersion(ctx, tx, "mail"); err != nil {
			return err
		}
		if err := freshSetting(ctx, tx, in.Version, shown, "mail"); err != nil {
			return err
		}
		bad := check(next.Check())
		switch {
		case in.Password != nil:
			next.Password = *in.Password
			bad = next.Check()
		case next.Username == "":
			// Without a username the password has no use.
		case lost, old.Password != "" && (next.Host != old.Host || next.Port != old.Port || next.Security != old.Security || next.Username != old.Username):
			// Otherwise pointing the settings at another server would hand it
			// a password that nobody can read here.
			bad["password"] = "enter_again"
		default:
			next.Password = old.Password
		}
		if err := bad.err(); err != nil {
			return err
		}
		if lost || next != old { // the password is sealed anew each time, which would count as a change
			if err := mail.Save(ctx, tx, a.Box, next); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE settings SET updated_by = ? WHERE key = 'mail'`, identity.From(ctx).UserID); err != nil {
				return err
			}
		}
		if version, err = settingVersion(ctx, tx, "mail"); err != nil {
			return err
		}
		type logged struct {
			MailSettings
			Password string `json:"password,omitempty"`
		}
		before, after := logged{MailSettings: peopleShowMail(old)}, logged{MailSettings: peopleShowMail(next)}
		if old.Password != next.Password {
			after.Password = "changed"
		}
		return audit(ctx, tx, "update", "setting", 0, 0, "mail", before, after)
	})
	if err != nil {
		return err
	}
	shown := peopleShowMail(next)
	shown.Version = version
	return httpx.JSON(w, 200, map[string]any{"configured": true, "settings": shown, "passwordLost": false})
}

func (a *API) peopleTestMail(w http.ResponseWriter, r *http.Request) error {
	var in struct{ To string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c := check{}
	if c.email("to", &in.To); in.To == "" {
		c["to"] = "required"
	}
	if err := c.err(); err != nil {
		return err
	}
	ctx := r.Context()
	lang, err := peopleLanguageOf(ctx, a.DB, identity.From(ctx).UserID)
	if err != nil {
		return err
	}
	if err := a.peopleSend(ctx, peopleLetter{To: in.To, Language: lang, Kind: "test"}); err != nil {
		return peopleMailError(err)
	}
	return peopleNoContent(w, nil)
}

// peopleMailError shows the server's own words: whoever fixes the settings
// needs them, and they never contain the password.
func peopleMailError(err error) error {
	if errors.Is(err, mail.ErrNotConfigured) {
		return &httpx.Error{Status: 409, Code: "mail_off", Message: "No mail server is set up yet"}
	}
	return &httpx.Error{Status: 502, Code: "mail_failed", Message: "The mail server did not accept the message", Details: err.Error()}
}

func peopleLanguageOf(ctx context.Context, q peopleQuerier, user int64) (lang string, err error) {
	err = q.QueryRowContext(ctx, `SELECT `+peopleReads("users")+` FROM users WHERE id = ?`, user).Scan(&lang)
	return lang, err
}
