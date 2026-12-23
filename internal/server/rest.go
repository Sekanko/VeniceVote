package server

import (
	"context"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/Sekanko/VeniceVote/internal/announce"
	"github.com/Sekanko/VeniceVote/internal/api"
	"github.com/Sekanko/VeniceVote/internal/apperr"
	"github.com/Sekanko/VeniceVote/internal/auth"
	"github.com/Sekanko/VeniceVote/internal/limit"
	"github.com/Sekanko/VeniceVote/internal/moderation"
	"github.com/Sekanko/VeniceVote/internal/polls"
	"github.com/Sekanko/VeniceVote/internal/store"
)

// rest łączy wygenerowany interfejs REST z logiką. Zasady ankiet są w pakiecie polls.
type rest struct {
	st         *store.Store
	polls      *polls.Service
	announce   *announce.Service
	searches   *limit.PerUser
	moderation *moderation.Service
}

var errNotAdmin = &apperr.Error{Status: http.StatusForbidden, Code: "not_admin", Message: "Może to zrobić tylko administrator."}

func (h *rest) register(mux *http.ServeMux) {
	badRequest := func(w http.ResponseWriter, r *http.Request, err error) {
		apperr.Write(w, &apperr.Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "Nieprawidłowe żądanie."})
	}
	strict := api.NewStrictHandlerWithOptions(h, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  badRequest,
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) { apperr.Write(w, err) },
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{BaseRouter: mux, ErrorHandlerFunc: badRequest})
}

func me(ctx context.Context) api.User { return polls.User(auth.FromContext(ctx).User) }

func (h *rest) GetHealth(context.Context, api.GetHealthRequestObject) (api.GetHealthResponseObject, error) {
	return api.GetHealth200JSONResponse{Status: "ok"}, nil
}

func (h *rest) GetMe(ctx context.Context, _ api.GetMeRequestObject) (api.GetMeResponseObject, error) {
	user := me(ctx)
	if auth.FromContext(ctx).Admin {
		admin := true
		user.Admin = &admin
	}
	return api.GetMe200JSONResponse(user), nil
}

func (h *rest) SearchUsers(ctx context.Context, r api.SearchUsersRequestObject) (api.SearchUsersResponseObject, error) {
	if !h.searches.Allow(me(ctx).Id) {
		return nil, apperr.TooMany
	}
	term := strings.ToLower(strings.TrimSpace(r.Params.Q))
	found := api.SearchUsers200JSONResponse{}
	if utf8.RuneCountInString(term) < 2 {
		return found, nil
	}
	rows, err := h.st.SearchUsers(ctx, term)
	for _, row := range rows {
		found = append(found, polls.User(row))
	}
	return found, err
}

func (h *rest) ListPolls(ctx context.Context, r api.ListPollsRequestObject) (api.ListPollsResponseObject, error) {
	var before string
	if r.Params.Before != nil {
		before = *r.Params.Before
	}
	page, err := h.polls.List(ctx, me(ctx).Id, r.Params.Scope, r.Params.Active != nil && *r.Params.Active, before)
	return api.ListPolls200JSONResponse(page), err
}

func (h *rest) CreatePoll(ctx context.Context, r api.CreatePollRequestObject) (api.CreatePollResponseObject, error) {
	poll, err := h.polls.Create(ctx, me(ctx).Id, *r.Body)
	return api.CreatePoll201JSONResponse(polls.View(poll, me(ctx).Id)), err
}

func (h *rest) GetPoll(ctx context.Context, r api.GetPollRequestObject) (api.GetPollResponseObject, error) {
	poll, err := h.polls.Get(ctx, me(ctx).Id, r.Id)
	return api.GetPoll200JSONResponse(polls.View(poll, me(ctx).Id)), err
}

func (h *rest) UpdatePoll(ctx context.Context, r api.UpdatePollRequestObject) (api.UpdatePollResponseObject, error) {
	poll, err := h.polls.Update(ctx, me(ctx).Id, r.Id, *r.Body)
	return api.UpdatePoll200JSONResponse(polls.View(poll, me(ctx).Id)), err
}

func (h *rest) Vote(ctx context.Context, r api.VoteRequestObject) (api.VoteResponseObject, error) {
	poll, err := h.polls.Vote(ctx, me(ctx), r.Id, r.Body.OptionIds)
	return api.Vote200JSONResponse(polls.View(poll, me(ctx).Id)), err
}

func (h *rest) JoinPoll(ctx context.Context, r api.JoinPollRequestObject) (api.JoinPollResponseObject, error) {
	poll, err := h.polls.Join(ctx, me(ctx).Id, r.Id)
	return api.JoinPoll200JSONResponse(polls.View(poll, me(ctx).Id)), err
}

func (h *rest) DeclinePoll(ctx context.Context, r api.DeclinePollRequestObject) (api.DeclinePollResponseObject, error) {
	return api.DeclinePoll204Response{}, h.polls.Decline(ctx, me(ctx).Id, r.Id)
}

func (h *rest) SetEntries(ctx context.Context, r api.SetEntriesRequestObject) (api.SetEntriesResponseObject, error) {
	poll, err := h.polls.SetEntries(ctx, me(ctx).Id, r.Id, r.Body.Open)
	return api.SetEntries200JSONResponse(polls.View(poll, me(ctx).Id)), err
}

func (h *rest) ClosePoll(ctx context.Context, r api.ClosePollRequestObject) (api.ClosePollResponseObject, error) {
	poll, err := h.polls.Close(ctx, me(ctx).Id, r.Id)
	return api.ClosePoll200JSONResponse(polls.View(poll, me(ctx).Id)), err
}

func (h *rest) SpinPoll(ctx context.Context, r api.SpinPollRequestObject) (api.SpinPollResponseObject, error) {
	poll, err := h.polls.Spin(ctx, me(ctx).Id, r.Id)
	return api.SpinPoll200JSONResponse(polls.View(poll, me(ctx).Id)), err
}

func (h *rest) CancelPoll(ctx context.Context, r api.CancelPollRequestObject) (api.CancelPollResponseObject, error) {
	poll, err := h.polls.Cancel(ctx, me(ctx).Id, r.Id)
	return api.CancelPoll200JSONResponse(polls.View(poll, me(ctx).Id)), err
}

func (h *rest) AnnouncePoll(ctx context.Context, r api.AnnouncePollRequestObject) (api.AnnouncePollResponseObject, error) {
	poll, err := h.announce.Send(ctx, me(ctx).Id, r.Id, *r.Body)
	return api.AnnouncePoll200JSONResponse(polls.View(poll, me(ctx).Id)), err
}

func (h *rest) GetDiscord(ctx context.Context, _ api.GetDiscordRequestObject) (api.GetDiscordResponseObject, error) {
	found, err := h.announce.List(ctx, me(ctx).Id)
	return api.GetDiscord200JSONResponse(found), err
}

func (h *rest) SetDiscordChannel(ctx context.Context, r api.SetDiscordChannelRequestObject) (api.SetDiscordChannelResponseObject, error) {
	return api.SetDiscordChannel204Response{}, h.announce.SetChannel(ctx, me(ctx).Id, r.Id, r.Body.ChannelId)
}

func (h *rest) DisconnectDiscord(ctx context.Context, r api.DisconnectDiscordRequestObject) (api.DisconnectDiscordResponseObject, error) {
	return api.DisconnectDiscord204Response{}, h.announce.Disconnect(ctx, me(ctx).Id, r.Id)
}

func (h *rest) TestDiscord(ctx context.Context, r api.TestDiscordRequestObject) (api.TestDiscordResponseObject, error) {
	return api.TestDiscord204Response{}, h.announce.Test(ctx, me(ctx).Id, r.Id)
}

func (h *rest) ListTemplates(ctx context.Context, _ api.ListTemplatesRequestObject) (api.ListTemplatesResponseObject, error) {
	templates, err := h.polls.ListTemplates(ctx, me(ctx).Id)
	return api.ListTemplates200JSONResponse(templates), err
}

func (h *rest) CreateTemplate(ctx context.Context, r api.CreateTemplateRequestObject) (api.CreateTemplateResponseObject, error) {
	t, err := h.polls.CreateTemplate(ctx, me(ctx).Id, *r.Body)
	return api.CreateTemplate201JSONResponse(t), err
}

func (h *rest) GetTemplate(ctx context.Context, r api.GetTemplateRequestObject) (api.GetTemplateResponseObject, error) {
	t, err := h.polls.GetTemplate(ctx, me(ctx).Id, r.Id)
	return api.GetTemplate200JSONResponse(t), err
}

func (h *rest) UpdateTemplate(ctx context.Context, r api.UpdateTemplateRequestObject) (api.UpdateTemplateResponseObject, error) {
	t, err := h.polls.UpdateTemplate(ctx, me(ctx).Id, r.Id, *r.Body)
	return api.UpdateTemplate200JSONResponse(t), err
}

func (h *rest) DeleteTemplate(ctx context.Context, r api.DeleteTemplateRequestObject) (api.DeleteTemplateResponseObject, error) {
	return api.DeleteTemplate204Response{}, h.polls.DeleteTemplate(ctx, me(ctx).Id, r.Id)
}

func (h *rest) CreateReport(ctx context.Context, r api.CreateReportRequestObject) (api.CreateReportResponseObject, error) {
	number, err := h.moderation.Submit(ctx, *r.Body)
	return api.CreateReport201JSONResponse{Number: number}, err
}

func (h *rest) ListReports(ctx context.Context, _ api.ListReportsRequestObject) (api.ListReportsResponseObject, error) {
	if !auth.FromContext(ctx).Admin {
		return nil, errNotAdmin
	}
	reports, err := h.moderation.List(ctx)
	return api.ListReports200JSONResponse(reports), err
}

func (h *rest) DecideReport(ctx context.Context, r api.DecideReportRequestObject) (api.DecideReportResponseObject, error) {
	if !auth.FromContext(ctx).Admin {
		return nil, errNotAdmin
	}
	return api.DecideReport204Response{}, h.moderation.Decide(ctx, r.Number, *r.Body)
}

func (h *rest) ListRemovals(ctx context.Context, _ api.ListRemovalsRequestObject) (api.ListRemovalsResponseObject, error) {
	removals, err := h.moderation.Removals(ctx, me(ctx).Id)
	return api.ListRemovals200JSONResponse(removals), err
}

func (h *rest) DismissRemoval(ctx context.Context, r api.DismissRemovalRequestObject) (api.DismissRemovalResponseObject, error) {
	return api.DismissRemoval204Response{}, h.moderation.Dismiss(ctx, me(ctx).Id, r.Number)
}
