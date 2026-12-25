package identity

import "context"

// keepLanguage stores the language of the page somebody signs in on, as long as
// none is stored: from then on their letters come in it, also the one about an old
// password that opens no session any more. Imported accounts have none.
func (s *Service) keepLanguage(ctx context.Context, user int64, language string) error {
	if language != "en" && language != "zh" {
		return nil
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE users SET prefs = json_set(prefs, '$.language', ?) WHERE id = ? AND coalesce(json_extract(prefs, '$.language'), '') = ''`, language, user)
	return err
}
