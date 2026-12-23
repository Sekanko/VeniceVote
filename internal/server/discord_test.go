package server_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Sekanko/VeniceVote/internal/api"
	"github.com/Sekanko/VeniceVote/internal/discordtest"
)

// addBot przechodzi dodawanie bota i zwraca adres, na który trafia użytkownik.
func (c *client) addBot(guildID string) string {
	c.t.Helper()
	return c.redirect(c.redirect(c.redirect(c.url+"/api/discord/connect") + "&guild_id=" + guildID))
}

func (c *client) servers() []api.DiscordServer {
	c.t.Helper()
	var out api.Discord
	c.must(200, "GET", "/api/discord", nil, &out)
	return out.Servers
}

func target(channelID string, auto bool, message string) *api.DiscordTarget {
	return &api.DiscordTarget{GuildId: "101", ChannelId: channelID, Auto: auto, Message: message}
}

func discordPoll(title string, target *api.DiscordTarget) api.PollInput {
	return api.PollInput{
		Title: title, VoteRule: api.VoteRule{Counts: []int{1}}, Discord: target,
		Options:      []api.OptionInput{{Label: "Pizza", Kind: api.Basic}, {Label: "Sushi", Kind: api.Basic}},
		Participants: []api.ParticipantInput{{UserId: "anna"}, {UserId: "bartek"}},
	}
}

// spun tworzy ankietę, oddaje głos Anny na pierwszą opcję i uruchamia koło, które już stanęło.
func (c *client) spun(in api.PollInput) api.Poll {
	c.t.Helper()
	var poll api.Poll
	c.must(201, "POST", "/api/polls", in, &poll)
	c.must(200, "POST", "/api/polls/"+poll.Id+"/vote", api.VoteInput{OptionIds: []string{poll.Options[0].Id}}, nil)
	c.must(200, "POST", "/api/polls/"+poll.Id+"/spin", nil, nil)
	c.stopWheel(poll.Id)
	return poll
}

func (c *client) stopWheel(pollID string) {
	c.t.Helper()
	if _, err := c.st.DB.Exec("UPDATE spins SET start_at = start_at - 20000 WHERE poll_id = ?", pollID); err != nil {
		c.t.Fatal(err)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 100 {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("nie doczekano się: " + what)
}

func TestDiscordConnect(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	if got := anna.addBot("101"); got != "/discord?added=101" {
		t.Fatalf("po dodaniu bota: %q", got)
	}
	servers := anna.servers()
	if len(servers) != 1 || servers[0].Name != "Rada Dziesięciu" || servers[0].ChannelId != nil {
		t.Fatalf("serwery: %+v", servers)
	}
	var names []string
	for _, c := range servers[0].Channels {
		names = append(names, c.Name)
	}
	if got := strings.Join(names, " "); got != "ogólny wyniki tylko-do-odczytu" {
		t.Errorf("kanały (bez głosowych, w kolejności Discorda): %q", got)
	}

	anna.must(422, "POST", "/api/discord/101/test", nil, nil) // jeszcze bez kanału
	anna.must(422, "PUT", "/api/discord/101", api.ChannelInput{ChannelId: "211"}, nil)
	anna.must(204, "PUT", "/api/discord/101", api.ChannelInput{ChannelId: "202"}, nil)
	if got := anna.servers()[0].ChannelId; got == nil || *got != "202" {
		t.Errorf("domyślny kanał: %v", got)
	}
	anna.must(204, "POST", "/api/discord/101/test", nil, nil)
	if got := a.discord.Messages(); len(got) != 1 || got[0].Channel != "wyniki" {
		t.Errorf("próbna wiadomość: %+v", got)
	}

	// Cudzy serwer nie istnieje: ani na liście, ani jako cel.
	if got := bartek.servers(); len(got) != 0 {
		t.Errorf("Bartek widzi %+v", got)
	}
	bartek.must(422, "PUT", "/api/discord/101", api.ChannelInput{ChannelId: "202"}, nil)
	bartek.must(422, "POST", "/api/discord/101/test", nil, nil)
	bartek.must(404, "DELETE", "/api/discord/101", nil, nil)
	bartek.must(422, "POST", "/api/polls", discordPoll("Cudzy kanał", target("202", true, "")), nil)

	a.discord.Kick("101")
	time.Sleep(10 * time.Millisecond)
	anna.must(204, "DELETE", "/api/discord/101", nil, nil)
	if got := anna.servers(); len(got) != 0 {
		t.Errorf("po odłączeniu: %+v", got)
	}
}

func TestDiscordConnectRefusals(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	invite := bartek.redirect(bartek.url + "/api/discord/connect")
	callback := bartek.redirect(invite + "&guild_id=101")
	// Link Bartka otwarty przez Annę nie podłącza jej cudzego serwera.
	if got := anna.redirect(callback); got != "/discord?error=expired" {
		t.Errorf("cudzy link: %q", got)
	}
	u, _ := url.Parse(callback)
	q := u.Query()
	q.Set("code", "zmyslony")
	if got := bartek.redirect(a.url + u.Path + "?" + q.Encode()); got != "/discord?error=failed" {
		t.Errorf("zmyślony kod: %q", got)
	}
	q.Del("code")
	q.Set("error", "access_denied")
	if got := bartek.redirect(a.url + u.Path + "?" + q.Encode()); got != "/discord?error=access_denied" {
		t.Errorf("anulowanie: %q", got)
	}
	for _, c := range []*client{anna, bartek} {
		if got := c.servers(); len(got) != 0 {
			t.Errorf("%s ma serwery %+v", c.id, got)
		}
	}
	if got := a.browser().call("GET", "/api/discord/connect", nil, nil); got != http.StatusUnauthorized {
		t.Errorf("bez logowania: %d", got)
	}
}

func TestDiscordAutomatic(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	anna.addBot("101")

	var poll api.Poll
	anna.must(201, "POST", "/api/polls", discordPoll("Co jemy?", target("202", true, "")), &poll)
	if poll.Discord == nil || poll.Discord.ChannelName != "wyniki" || !poll.ResultOnDiscord {
		t.Errorf("ustawienia właściciela: %+v", poll.Discord)
	}
	if seen := bartek.poll(poll.Id); seen.Discord != nil || !seen.ResultOnDiscord {
		t.Errorf("Bartek ma wiedzieć tylko, że wynik trafi na Discorda: %+v", seen.Discord)
	}
	anna.must(200, "POST", "/api/polls/"+poll.Id+"/vote", api.VoteInput{OptionIds: []string{poll.Options[0].Id}}, nil)
	anna.must(200, "POST", "/api/polls/"+poll.Id+"/spin", nil, nil)
	time.Sleep(200 * time.Millisecond)
	if got := a.discord.Messages(); len(got) != 0 {
		t.Fatalf("wynik wysłany, zanim koło stanęło: %+v", got)
	}
	anna.must(409, "POST", "/api/polls/"+poll.Id+"/discord", api.AnnounceInput{GuildId: "101", ChannelId: "202"}, nil)

	a.discord.Fail(http.StatusTooManyRequests) // prośba o chwilę przerwy to nie porażka
	anna.stopWheel(poll.Id)
	eventually(t, "wysłanie", func() bool { return anna.poll(poll.Id).Discord.SentAt != nil })
	time.Sleep(200 * time.Millisecond)
	got := a.discord.Messages()
	want := "🎡 **Co jemy?**\nWygrywa: **Pizza** (100%)\nFrekwencja: 50% (1 z 2 uprawnionych)"
	if len(got) != 1 || got[0].Channel != "wyniki" || got[0].Content != want {
		t.Errorf("wiadomości: %+v", got)
	}
}

func TestDiscordFailures(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	anna.addBot("101")

	problem := func(id string) string {
		if p := anna.poll(id).Discord; p != nil && p.Problem != nil {
			return *p.Problem
		}
		return ""
	}
	silent := anna.spun(discordPoll("Bez uprawnień", target(discordtest.ReadOnlyChannel, true, "")))
	eventually(t, "opis braku uprawnień", func() bool { return strings.Contains(problem(silent.Id), "uprawnienia") })

	// Właściciel naprawia to z pokoju: inny kanał i własna treść.
	send := api.AnnounceInput{GuildId: "101", ChannelId: "201", Message: "Mamy to: {wynik}!"}
	bartek.must(403, "POST", "/api/polls/"+silent.Id+"/discord", send, nil)
	var sent api.Poll
	anna.must(200, "POST", "/api/polls/"+silent.Id+"/discord", send, &sent)
	if d := sent.Discord; d.SentAt == nil || d.Problem != nil || d.ChannelName != "ogólny" {
		t.Errorf("po ręcznym wysłaniu: %+v", d)
	}
	if got := a.discord.Messages(); len(got) != 1 || got[0].Content != "Mamy to: Pizza!" {
		t.Errorf("wiadomości: %+v", got)
	}

	// Nieudana powtórka nie udaje wysłanej i nie zaciera poprzedniej.
	send.ChannelId = discordtest.ReadOnlyChannel
	anna.must(409, "POST", "/api/polls/"+silent.Id+"/discord", send, nil)
	if d := anna.poll(silent.Id).Discord; d.SentAt == nil || d.ChannelName != "ogólny" || d.Problem != nil {
		t.Errorf("po nieudanej powtórce: %+v", d)
	}

	// Awaria Discorda: próba zostanie ponowiona.
	a.discord.Fail(500)
	later := anna.spun(discordPoll("Awaria", target("202", true, "")))
	eventually(t, "zapis awarii", func() bool { return strings.Contains(problem(later.Id), "nie odpowiada") })
	if _, err := a.st.DB.Exec("UPDATE poll_announcements SET next_try_at = 0 WHERE poll_id = ?", later.Id); err != nil {
		t.Fatal(err)
	}
	eventually(t, "ponowienie", func() bool { return anna.poll(later.Id).Discord.SentAt != nil })

	// Odłączony serwer nie dostanie już nic.
	var waiting api.Poll
	anna.must(201, "POST", "/api/polls", discordPoll("Odłączony", target("202", true, "")), &waiting)
	anna.must(204, "DELETE", "/api/discord/101", nil, nil)
	anna.must(200, "POST", "/api/polls/"+waiting.Id+"/vote", api.VoteInput{OptionIds: []string{waiting.Options[0].Id}}, nil)
	anna.must(200, "POST", "/api/polls/"+waiting.Id+"/spin", nil, nil)
	anna.stopWheel(waiting.Id)
	eventually(t, "opis odłączenia", func() bool { return strings.Contains(problem(waiting.Id), "nie jest podłączony") })
	if got := len(a.discord.Messages()); got != 2 {
		t.Errorf("wiadomości: %d, oczekiwano 2", got)
	}
}

func TestDiscordSettings(t *testing.T) {
	a := newApp(t)
	anna := a.login("anna")
	a.login("bartek") // zaprosić można tylko kogoś, kto już się logował
	anna.addBot("101")
	var poll api.Poll
	anna.must(201, "POST", "/api/polls", discordPoll("Ręcznie", target("202", false, "Wygrało {wynik}")), &poll)
	anna.must(422, "POST", "/api/polls", discordPoll("Za długo", target("202", true, strings.Repeat("ż", 1001))), nil)
	anna.must(422, "POST", "/api/polls", discordPoll("Zły kanał", target("../../x", true, "")), nil)

	anna.must(200, "PUT", "/api/polls/"+poll.Id, discordPoll("Ręcznie", target("201", false, "")), &poll)
	if d := poll.Discord; d.ChannelName != "ogólny" || d.Message != "" || d.Auto {
		t.Errorf("po edycji: %+v", d)
	}
	anna.must(200, "PUT", "/api/polls/"+poll.Id, discordPoll("Bez Discorda", nil), nil)
	if off := anna.poll(poll.Id); off.Discord != nil || off.ResultOnDiscord {
		t.Errorf("po wyłączeniu: %+v", off.Discord)
	}

	var template api.Template
	anna.must(201, "POST", "/api/templates", api.TemplateInput{Name: "Obiad", Config: discordPoll("", target("202", true, "{koło}"))}, &template)
	if d := template.Config.Discord; d == nil || d.ChannelId != "202" || !d.Auto || d.Message != "{koło}" {
		t.Errorf("szablon: %+v", d)
	}

	manual := anna.spun(discordPoll("Ręczna", target("202", false, "")))
	time.Sleep(250 * time.Millisecond)
	if got := a.discord.Messages(); len(got) != 0 || anna.poll(manual.Id).Discord.Problem != nil {
		t.Errorf("ręczna wysyłka ruszyła sama: %+v", got)
	}
}
