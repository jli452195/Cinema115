package service

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"
)

func normalizeMemberNote(note string) (string, error) {
	for _, r := range note {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return "", memberError("备注不能包含换行或控制字符")
		}
	}
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > 40 {
		return "", memberError("备注不能超过 40 个字符")
	}
	return note, nil
}

func (s *MemberPlaybackService) SetMemberNote(ctx context.Context, id, note string) (string, error) {
	note, err := normalizeMemberNote(note)
	if err != nil {
		return "", err
	}
	if err := s.lockCreation(ctx); err != nil {
		return "", err
	}
	defer s.unlock()
	c := s.emby.snapshot()
	if c.ServerID == "" || c.APIKey == "" {
		return "", memberError("请先配置 Emby")
	}
	remote, err := s.mainMemberIdentity(ctx, c, s.NewEmby(c.URL, c.APIKey), id, true)
	if err != nil {
		return "", err
	}
	if !s.endpointCurrent(playbackEndpoint{EmbyConfig: c}) {
		return "", ErrAccountChanged
	}
	r := s.record(id)
	if r.UserID == "" {
		if _, err := s.observeUser(ctx, c, remote); err != nil {
			return "", err
		}
		r = s.record(id)
	}
	r.Note = note
	return note, s.save(ctx, r)
}
