package server_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Sekanko/VeniceVote/internal/api"
)

func basic(labels ...string) []api.OptionInput {
	var options []api.OptionInput
	for _, l := range labels {
		options = append(options, api.OptionInput{Label: l, Kind: api.Basic})
	}
	return options
}

func special(label string, percent int) api.OptionInput {
	return api.OptionInput{Label: label, Kind: api.Special, Percent: &percent}
}

func people(ids ...string) []api.ParticipantInput {
	list := []api.ParticipantInput{}
	for _, id := range ids {
		list = append(list, api.ParticipantInput{UserId: id})
	}
	return list
}

func dinner(ids ...string) api.PollInput {
	return api.PollInput{
		Title: "Co jemy?", Options: basic("Pizza", "Sushi", "Burger", "Kebab", "Zupa"),
		VoteRule: api.VoteRule{Counts: []int{1, 3}, All: true}, Participants: people(ids...),
	}
}

func (c *client) create(in api.PollInput) api.Poll {
	c.t.Helper()
	var poll api.Poll
	c.must(201, "POST", "/api/polls", in, &poll)
	return poll
}

func (c *client) vote(poll api.Poll, picks ...int) int {
	c.t.Helper()
	ids := []string{}
	for _, i := range picks {
		ids = append(ids, poll.Options[i].Id)
	}
	return c.call("POST", "/api/polls/"+poll.Id+"/vote", api.VoteInput{OptionIds: ids}, nil)
}

func (c *client) poll(id string) api.Poll {
	c.t.Helper()
	var poll api.Poll
	c.must(200, "GET", "/api/polls/"+id, nil, &poll)
	return poll
}

func TestInvalidPollsAreRefused(t *testing.T) {
	a := newApp(t)
	c := a.login("anna")
	for name, change := range map[string]func(*api.PollInput){
		"pusty tytuł":             func(p *api.PollInput) { p.Title = "  " },
		"jedna opcja":             func(p *api.PollInput) { p.Options = append(basic("Pizza"), special("Los", 5)) },
		"powtórzona opcja":        func(p *api.PollInput) { p.Options = basic("Pizza", " pizza ") },
		"specjalne ponad 99%":     func(p *api.PollInput) { p.Options = append(p.Options, special("A", 50), special("B", 50)) },
		"specjalna bez %":         func(p *api.PollInput) { p.Options = append(p.Options, api.OptionInput{Label: "A", Kind: api.Special}) },
		"nieznany rodzaj":         func(p *api.PollInput) { p.Options = append(p.Options, api.OptionInput{Label: "A", Kind: "x"}) },
		"brak zasady":             func(p *api.PollInput) { p.VoteRule = api.VoteRule{Counts: []int{}} },
		"więcej głosów niż opcji": func(p *api.PollInput) { p.VoteRule.Counts = []int{6} },
		"bez osób":                func(p *api.PollInput) { p.Participants = people() },
		"osoba dwa razy":          func(p *api.PollInput) { p.Participants = people("anna", "anna") },
		"nieznana osoba":          func(p *api.PollInput) { p.Participants = people("nikt") },
		"za długa nazwa":          func(p *api.PollInput) { p.Options[0].Label = strings.Repeat("ż", 81) },
	} {
		in := dinner("anna")
		change(&in)
		if got := c.call("POST", "/api/polls", in, nil); got != 422 {
			t.Errorf("%s: status %d", name, got)
		}
	}
	in := dinner("anna")
	in.Options[0].Label = strings.Repeat("ż", 80)
	in.Options = append(in.Options, special("A", 49), special("B", 50))
	c.create(in)
}

func TestVoteCountMustMatchTheRule(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	for n, want := range map[int]int{0: 422, 1: 200, 2: 422, 3: 200, 4: 422, 5: 200} {
		poll := anna.create(dinner("anna", "bartek"))
		if got := bartek.vote(poll, []int{0, 1, 2, 3, 4}[:n]...); got != want {
			t.Errorf("%d głosów: status %d, oczekiwano %d", n, got, want)
		}
	}
	poll := anna.create(dinner("bartek"))
	if got := bartek.vote(poll, 0, 0, 1); got != 422 {
		t.Errorf("ta sama opcja dwa razy: %d", got)
	}
}

func TestPersonalRuleWins(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	in := dinner("anna", "bartek")
	in.Participants[1].VoteRule = &api.VoteRule{Counts: []int{2}}
	poll := anna.create(in)
	if got := bartek.vote(poll, 0); got != 422 {
		t.Errorf("zasada ankiety zamiast osobistej: %d", got)
	}
	if got := bartek.vote(poll, 0, 1); got != 200 {
		t.Errorf("zasada osobista: %d", got)
	}
}

func TestSpecialOptionsCannotBeVotedFor(t *testing.T) {
	a := newApp(t)
	c := a.login("anna")
	in := dinner("anna")
	in.Options = append(in.Options, special("Los", 10))
	if got := c.vote(c.create(in), 5); got != 422 {
		t.Fatalf("status %d", got)
	}
}

func TestVoteIsFinal(t *testing.T) {
	a := newApp(t)
	c := a.login("anna")
	poll := c.create(dinner("anna"))
	c.vote(poll, 0)
	if got := c.vote(poll, 1); got != 409 {
		t.Fatalf("drugi głos: %d", got)
	}
	if got := c.call("PUT", "/api/polls/"+poll.Id, dinner("anna"), nil); got != 409 {
		t.Fatalf("edycja po głosie: %d", got)
	}
}

func TestStrangersDoNotSeeThePoll(t *testing.T) {
	a := newApp(t)
	anna, bartek, stranger := a.login("anna"), a.login("bartek"), a.login("dawid")
	poll := anna.create(dinner("bartek"))
	path := "/api/polls/" + poll.Id
	stranger.must(404, "GET", path, nil, nil)
	stranger.must(404, "GET", path+"/room", nil, nil)
	stranger.must(404, "POST", path+"/close", nil, nil)
	if got := stranger.vote(poll, 0); got != 404 {
		t.Errorf("głos obcego: %d", got)
	}
	if got := anna.vote(poll, 0); got != 403 {
		t.Errorf("głos nieprzypisanego właściciela: %d", got)
	}
	bartek.must(403, "POST", path+"/close", nil, nil)
	bartek.must(403, "POST", path+"/cancel", nil, nil)
	bartek.must(403, "PUT", path, dinner("bartek"), nil)
	a.browser().must(401, "GET", path, nil, nil)
}

func TestOthersVotesAreHiddenUntilYouVote(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	poll := anna.create(dinner("anna", "bartek"))
	anna.vote(poll, 2)
	before := bartek.poll(poll.Id)
	if !before.Participants[0].HasVoted || before.Participants[0].OptionIds != nil {
		t.Fatalf("przed głosem widać: %+v", before.Participants[0])
	}
	bartek.vote(poll, 1)
	after := bartek.poll(poll.Id).Participants[0].OptionIds
	if after == nil || (*after)[0] != poll.Options[2].Id {
		t.Fatalf("po głosie widać: %v", after)
	}
}

func TestEditBeforeTheFirstVote(t *testing.T) {
	a := newApp(t)
	anna := a.login("anna")
	a.login("bartek")
	poll := anna.create(dinner("anna"))
	in := dinner("bartek", "anna")
	in.Title, in.Options = "Co oglądamy?", append(basic("Film", "Serial", "Mecz"), special("Los", 20))
	var updated api.Poll
	anna.must(200, "PUT", "/api/polls/"+poll.Id, in, &updated)
	if updated.Title != "Co oglądamy?" || len(updated.Options) != 4 || updated.Participants[0].User.Id != "bartek" {
		t.Fatalf("%+v", updated)
	}
	if got := anna.vote(poll, 0); got != 422 { // stare id opcji
		t.Fatalf("głos na nieaktualną opcję: %d", got)
	}
}

func TestCloseAndCancel(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	poll := anna.create(dinner("anna", "bartek"))
	path := "/api/polls/" + poll.Id
	anna.must(409, "POST", path+"/close", nil, nil) // nikt nie zagłosował
	anna.vote(poll, 0)
	anna.must(200, "POST", path+"/close", nil, nil)
	if got := bartek.vote(poll, 0); got != 409 {
		t.Fatalf("głos po zamknięciu: %d", got)
	}
	anna.must(200, "POST", path+"/cancel", nil, nil)
	anna.must(409, "POST", path+"/cancel", nil, nil)
	if got := anna.poll(poll.Id).Status; got != api.Cancelled {
		t.Fatalf("status %s", got)
	}
}

func TestListsArePaged(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	for i := range 35 {
		in := dinner("bartek")
		in.Title = fmt.Sprint(i)
		anna.create(in)
	}
	for _, list := range []struct {
		who   *client
		scope string
	}{{anna, "owned"}, {bartek, "assigned"}} {
		var first, second api.PollPage
		list.who.must(200, "GET", "/api/polls?scope="+list.scope, nil, &first)
		if len(first.Items) != 30 || first.NextBefore == nil || first.Items[0].Title != "34" {
			t.Fatalf("%s: %d ankiet, pierwsza %q", list.scope, len(first.Items), first.Items[0].Title)
		}
		list.who.must(200, "GET", "/api/polls?scope="+list.scope+"&before="+*first.NextBefore, nil, &second)
		if len(second.Items) != 5 || second.NextBefore != nil || second.Items[4].Title != "0" {
			t.Fatalf("%s: druga strona %+v", list.scope, second)
		}
	}
	var none api.PollPage
	anna.must(200, "GET", "/api/polls?scope=assigned", nil, &none)
	if len(none.Items) != 0 {
		t.Fatal("właściciel nie jest przypisany")
	}
	anna.must(422, "GET", "/api/polls?scope=x", nil, nil)
}

func TestActiveFilterAndDailyLimit(t *testing.T) {
	a := newApp(t)
	anna := a.login("anna")
	open := anna.create(dinner("anna"))
	for i := range 49 {
		id := anna.create(dinner("anna")).Id
		if i < 40 {
			if _, err := a.st.DB.Exec("UPDATE polls SET status = 'cancelled' WHERE id = ?", id); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, scope := range []string{"owned", "assigned"} {
		var page api.PollPage
		anna.must(200, "GET", "/api/polls?active=true&scope="+scope, nil, &page)
		if len(page.Items) != 10 || page.Items[9].Id != open.Id {
			t.Fatalf("%s: %d otwartych ankiet", scope, len(page.Items))
		}
	}
	anna.must(409, "POST", "/api/polls", dinner("anna"), nil)
}

func TestOversizedPersonIDIsRefused(t *testing.T) {
	a := newApp(t)
	config := dinner(strings.Repeat("x", 200_000))
	a.login("anna").must(422, "POST", "/api/templates", api.TemplateInput{Name: "x", Config: config}, nil)
}

func TestUserSearch(t *testing.T) {
	a := newApp(t)
	anna := a.login("anna")
	a.login("bartek")
	a.login("celina") // nazwa: Żaneta
	var found []api.User
	anna.must(200, "GET", "/api/users?q=%C5%BBAN", nil, &found) // ŻAN
	if len(found) != 1 || found[0].Id != "celina" {
		t.Fatalf("ŻAN: %+v", found)
	}
	for _, q := range []string{"a", "%25%25", "dawid"} { // za krótko; znaki LIKE; nigdy się nie zalogował
		anna.must(200, "GET", "/api/users?q="+q, nil, &found)
		if len(found) != 0 {
			t.Fatalf("%s: %+v", q, found)
		}
	}
	anna.must(200, "GET", "/api/users?q=bart", nil, &found)
	if found[0].AvatarUrl != nil {
		t.Fatalf("awatar z obcej domeny: %s", *found[0].AvatarUrl)
	}
}

func TestTemplates(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	config := dinner("anna", "bartek")
	config.Title = ""
	config.Options = append(config.Options, special("Los", 10))
	config.Participants[1].VoteRule = &api.VoteRule{Counts: []int{2}, All: false}
	var saved api.Template
	anna.must(201, "POST", "/api/templates", api.TemplateInput{Name: "Obiad", Config: config}, &saved)

	var loaded api.Template
	anna.must(200, "GET", "/api/templates/"+saved.Id, nil, &loaded)
	want, _ := json.Marshal(config)
	got, _ := json.Marshal(loaded.Config)
	if string(got) != string(want) {
		t.Fatalf("szablon zmienił treść:\n%s\n%s", got, want)
	}
	if len(loaded.Participants) != 2 || loaded.Participants[1].Name != "Bartek" {
		t.Fatalf("osoby: %+v", loaded.Participants)
	}

	path := "/api/templates/" + saved.Id
	bartek.must(404, "GET", path, nil, nil)
	bartek.must(404, "PUT", path, api.TemplateInput{Name: "x", Config: config}, nil)
	bartek.must(404, "DELETE", path, nil, nil)
	anna.must(422, "POST", "/api/templates", api.TemplateInput{Name: " ", Config: config}, nil)
	anna.must(200, "PUT", path, api.TemplateInput{Name: "Kolacja", Config: config}, &loaded)
	if loaded.Name != "Kolacja" {
		t.Fatal(loaded.Name)
	}

	if got := a.notify(a.oidc.Sign("secevent+jwt", a.deletionClaims("bartek", "j"))); got != 202 {
		t.Fatal(got)
	}
	var raw string
	if err := a.st.DB.QueryRow("SELECT config FROM templates").Scan(&raw); err != nil || strings.Contains(raw, "bartek") {
		t.Fatalf("id usuniętego konta w szablonie: %s, %v", raw, err)
	}
	anna.must(204, "DELETE", path, nil, nil)
	anna.must(404, "GET", path, nil, nil)
}

func TestAccountDeletionLeavesAnonymousHistory(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	finished := anna.create(dinner("anna", "bartek"))
	anna.vote(finished, 0)
	bartek.vote(finished, 1)
	if _, err := a.st.DB.Exec("UPDATE polls SET status = 'finished' WHERE id = ?", finished.Id); err != nil {
		t.Fatal(err)
	}
	open := anna.create(dinner("anna", "bartek"))
	bartek.vote(open, 0)
	bartek.create(dinner("anna"))

	if got := a.notify(a.oidc.Sign("secevent+jwt", a.deletionClaims("bartek", "j"))); got != 202 {
		t.Fatal(got)
	}

	ghost := anna.poll(finished.Id).Participants[1]
	if ghost.User.Deleted == nil || ghost.User.Name != "Dawny gracz" || ghost.User.Id == "bartek" || (*ghost.OptionIds)[0] != finished.Options[1].Id {
		t.Fatalf("historia: %+v", ghost)
	}
	if n := len(anna.poll(open.Id).Participants); n != 1 {
		t.Fatalf("w otwartej ankiecie zostało %d osób", n)
	}
	var mine api.PollPage
	anna.must(200, "GET", "/api/polls?scope=assigned", nil, &mine)
	if len(mine.Items) != 2 {
		t.Fatalf("ankieta usuniętej osoby została: %d", len(mine.Items))
	}
	var found []api.User
	anna.must(200, "GET", "/api/users?q=dawny", nil, &found)
	if len(found) != 0 {
		t.Fatal("ducha da się wyszukać")
	}
	for _, table := range []string{"users WHERE id", "sessions WHERE user_id", "polls WHERE owner_id", "poll_participants WHERE user_id", "vote_choices WHERE user_id"} {
		var n int
		if err := a.st.DB.QueryRow("SELECT count(*) FROM " + table + " = 'bartek'").Scan(&n); err != nil || n != 0 {
			t.Errorf("%s: %d, %v", table, n, err)
		}
	}
}
