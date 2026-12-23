package server_test

import (
	"testing"
	"time"

	"github.com/Sekanko/VeniceVote/internal/api"
)

func open(ids ...string) api.PollInput {
	in := dinner(ids...)
	in.Public = true
	return in
}

func (c *client) list(scope string) []api.PollSummary {
	c.t.Helper()
	var page api.PollPage
	c.must(200, "GET", "/api/polls?active=true&scope="+scope, nil, &page)
	return page.Items
}

func TestAnyoneCanJoinAPublicPoll(t *testing.T) {
	a := newApp(t)
	anna, bartek, celina := a.login("anna"), a.login("bartek"), a.login("celina")
	hidden := anna.create(dinner("anna"))
	poll := anna.create(open("anna"))
	path := "/api/polls/" + poll.Id
	if !poll.Public || !poll.EntriesOpen || hidden.Public {
		t.Fatalf("%+v", poll)
	}
	if found := bartek.list("public"); len(found) != 1 || found[0].Id != poll.Id || !found[0].Public {
		t.Fatalf("publiczne dla Bartka: %+v", found)
	}
	if found := anna.list("public"); len(found) != 0 {
		t.Fatalf("własna ankieta na liście publicznych: %+v", found)
	}

	// Przed dołączeniem nie widać ani treści, ani pokoju i nie da się głosować.
	bartek.must(403, "GET", path, nil, nil)
	bartek.must(403, "GET", path+"/room", nil, nil)
	if got := bartek.vote(poll, 0); got != 403 {
		t.Fatalf("głos bez dołączenia: %d", got)
	}
	bartek.must(404, "POST", "/api/polls/"+hidden.Id+"/join", nil, nil)

	anna.vote(poll, 0)
	var joined api.Poll
	bartek.must(200, "POST", path+"/join", nil, &joined)
	bartek.must(200, "POST", path+"/join", nil, &joined) // drugie kliknięcie nic nie psuje
	if len(joined.Participants) != 2 || joined.Participants[1].User.Id != "bartek" || joined.Participants[0].OptionIds != nil {
		t.Fatalf("po dołączeniu: %+v", joined.Participants)
	}
	if len(bartek.list("public")) != 0 || len(bartek.list("assigned")) != 1 {
		t.Fatal("po dołączeniu ankieta ma zmienić listę")
	}
	if got := bartek.vote(poll, 1); got != 200 {
		t.Fatalf("głos po dołączeniu: %d", got)
	}
	anna.must(200, "POST", path+"/spin", nil, nil)
	celina.must(403, "POST", path+"/join", nil, nil) // koło już ruszyło
	celina.must(403, "GET", path, nil, nil)
}

func TestOwnerCanLockEntries(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	poll := anna.create(open()) // publiczna nie potrzebuje zaproszonych
	path := "/api/polls/" + poll.Id
	bartek.must(403, "PUT", path+"/entries", api.EntriesInput{Open: false}, nil)

	var locked api.Poll
	anna.must(200, "PUT", path+"/entries", api.EntriesInput{Open: false}, &locked)
	if locked.EntriesOpen {
		t.Fatal("zapisy nadal otwarte")
	}
	bartek.must(403, "POST", path+"/join", nil, nil)
	if len(bartek.list("public")) != 0 {
		t.Fatal("zablokowana ankieta na liście publicznych")
	}
	anna.must(200, "PUT", path+"/entries", api.EntriesInput{Open: true}, nil)
	bartek.must(200, "POST", path+"/join", nil, nil)
	bartek.must(403, "PUT", path+"/entries", api.EntriesInput{Open: false}, nil)

	private := anna.create(dinner("anna"))
	anna.must(409, "PUT", "/api/polls/"+private.Id+"/entries", api.EntriesInput{Open: true}, nil)
}

func TestJoiningHoldsTheWheel(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	poll := anna.create(open("anna"))
	bartek.must(200, "POST", "/api/polls/"+poll.Id+"/join", nil, nil)
	anna.vote(poll, 0)
	room := anna.join(poll.Id)
	room.ready()
	room.noSpin(300 * time.Millisecond) // czeka na osobę, która dołączyła
	bartek.vote(poll, 1)
	room.spin() // Bartek zagłosował, ale nie przyszedł do pokoju
}
