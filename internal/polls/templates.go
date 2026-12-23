package polls

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Sekanko/VeniceVote/internal/api"
	"github.com/Sekanko/VeniceVote/internal/apperr"
	"github.com/Sekanko/VeniceVote/internal/store/db"
)

const (
	maxTemplates    = 100
	maxTemplateName = 80
)

func (s *Service) ListTemplates(ctx context.Context, userID string) ([]api.Template, error) {
	rows, err := s.st.ListTemplates(ctx, userID)
	if err != nil {
		return nil, err
	}
	templates := []api.Template{}
	for _, row := range rows {
		t, err := s.template(ctx, row)
		if err != nil {
			return nil, err
		}
		templates = append(templates, t)
	}
	return templates, nil
}

func (s *Service) GetTemplate(ctx context.Context, userID, id string) (api.Template, error) {
	row, err := s.st.GetTemplate(ctx, db.GetTemplateParams{ID: id, OwnerID: userID})
	if errors.Is(err, sql.ErrNoRows) {
		return api.Template{}, apperr.NotFound
	}
	if err != nil {
		return api.Template{}, err
	}
	return s.template(ctx, row)
}

// template odtwarza szablon bez osób, których konta już nie istnieją.
func (s *Service) template(ctx context.Context, row db.Template) (api.Template, error) {
	t := api.Template{Id: row.ID, Name: row.Name, CreatedAt: row.CreatedAt, Participants: []api.User{}}
	if err := json.Unmarshal([]byte(row.Config), &t.Config); err != nil {
		return t, err
	}
	users, err := findUsers(ctx, s.st.Queries, t.Config.Participants)
	if err != nil {
		return t, err
	}
	kept := []api.ParticipantInput{}
	for _, p := range t.Config.Participants {
		if user, ok := users[p.UserId]; ok {
			kept = append(kept, p)
			t.Participants = append(t.Participants, user)
		}
	}
	t.Config.Participants = kept
	return t, nil
}

func normalizeTemplate(in api.TemplateInput) (name, config string, err error) {
	if name, err = text(in.Name, "nazwa szablonu", maxTemplateName); err != nil {
		return "", "", err
	}
	clean, err := normalize(in.Config, true)
	return name, toJSON(clean), err
}

func (s *Service) CreateTemplate(ctx context.Context, userID string, in api.TemplateInput) (api.Template, error) {
	name, config, err := normalizeTemplate(in)
	if err != nil {
		return api.Template{}, err
	}
	id := newID()
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		n, err := q.CountTemplates(ctx, userID)
		if err != nil {
			return err
		}
		if n >= maxTemplates {
			return apperr.Conflict("too_many_templates", fmt.Sprintf("Możesz mieć najwyżej %d szablonów.", maxTemplates))
		}
		return q.InsertTemplate(ctx, db.InsertTemplateParams{ID: id, OwnerID: userID, Name: name, Config: config, CreatedAt: s.now().UnixMilli()})
	})
	if err != nil {
		return api.Template{}, err
	}
	return s.GetTemplate(ctx, userID, id)
}

func (s *Service) UpdateTemplate(ctx context.Context, userID, id string, in api.TemplateInput) (api.Template, error) {
	name, config, err := normalizeTemplate(in)
	if err != nil {
		return api.Template{}, err
	}
	n, err := s.st.UpdateTemplate(ctx, db.UpdateTemplateParams{Name: name, Config: config, ID: id, OwnerID: userID})
	if err == nil && n == 0 {
		err = apperr.NotFound
	}
	if err != nil {
		return api.Template{}, err
	}
	return s.GetTemplate(ctx, userID, id)
}

func (s *Service) DeleteTemplate(ctx context.Context, userID, id string) error {
	n, err := s.st.DeleteTemplate(ctx, db.DeleteTemplateParams{ID: id, OwnerID: userID})
	if err == nil && n == 0 {
		err = apperr.NotFound
	}
	return err
}
