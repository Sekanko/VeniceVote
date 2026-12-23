package server_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/mail"
	"strings"
	"testing"
	"time"

	"github.com/Sekanko/VeniceVote/internal/api"
	"github.com/Sekanko/VeniceVote/internal/moderation"
	"github.com/Sekanko/VeniceVote/internal/store/db"
)

type letter struct{ to, subject, body string }

// mailbox to najprostszy serwer SMTP: przyjmuje wszystko i oddaje przez kanał.
type mailbox struct {
	port    string
	letters chan letter
}

func newMailbox(t *testing.T) *mailbox {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	box := &mailbox{port: port, letters: make(chan letter, 100)}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go box.receive(conn)
		}
	}()
	return box
}

func (b *mailbox) receive(conn net.Conn) {
	defer conn.Close()
	in := bufio.NewReader(conn)
	fmt.Fprint(conn, "220 test\r\n")
	for {
		line, err := in.ReadString('\n')
		if err != nil {
			return
		}
		switch {
		case strings.HasPrefix(line, "QUIT"):
			fmt.Fprint(conn, "221 pa\r\n")
			return
		case !strings.HasPrefix(line, "DATA"):
			fmt.Fprint(conn, "250 ok\r\n")
			continue
		}
		fmt.Fprint(conn, "354 dalej\r\n")
		var raw strings.Builder
		for line, err = in.ReadString('\n'); err == nil && line != ".\r\n"; line, err = in.ReadString('\n') {
			raw.WriteString(line)
		}
		fmt.Fprint(conn, "250 ok\r\n")
		received, err := mail.ReadMessage(strings.NewReader(raw.String()))
		if err != nil {
			b.letters <- letter{subject: "zepsuty list: " + err.Error()}
			continue
		}
		subject, _ := new(mime.WordDecoder).DecodeHeader(received.Header.Get("Subject"))
		body, _ := io.ReadAll(quotedprintable.NewReader(received.Body))
		b.letters <- letter{to: received.Header.Get("To"), subject: subject, body: string(body)}
	}
}

func (b *mailbox) next(t *testing.T) letter {
	t.Helper()
	select {
	case l := <-b.letters:
		return l
	case <-time.After(5 * time.Second):
		t.Fatal("e-mail nie przyszedł")
		return letter{}
	}
}

func report(pollID, messageID, email string) map[string]any {
	return map[string]any{
		"category": "hate", "reason": "Obraża ludzi ze względu na pochodzenie.", "goodFaith": true,
		"pollId": pollID, "messageId": messageID, "email": email,
	}
}

func TestReportedMessageIsRemovedEverywhere(t *testing.T) {
	a := newApp(t)
	anna, bartek, doge := a.login("anna"), a.login("bartek"), a.login("doge")
	poll := anna.create(dinner("bartek"))
	bartek.vote(poll, 0)
	room := bartek.join(poll.Id)
	room.send(map[string]any{"type": "chat", "body": "Wstrętna obelga"})
	var insult api.ChatMessage
	if err := json.Unmarshal(room.next("czat", func(m message) bool { return m.Type == "chat" }).Message, &insult); err != nil {
		t.Fatal(err)
	}

	// Zgłasza osoba bez konta.
	var receipt api.ReportReceipt
	if status := a.browser().call("POST", "/api/reports", report(poll.Id, insult.Id, "swiadek@example.pl"), &receipt); status != 201 {
		t.Fatalf("zgłoszenie: status %d", status)
	}
	admin, confirmation := a.mails.next(t), a.mails.next(t)
	if admin.to != "<kontakt@example.pl>" || !strings.Contains(admin.subject, "zgłoszenie nr 1") {
		t.Errorf("list do administratora: %+v", admin)
	}
	if confirmation.to != "<swiadek@example.pl>" || !strings.Contains(confirmation.body, "potwierdzamy otrzymanie zgłoszenia treści nr 1") {
		t.Errorf("potwierdzenie: %+v", confirmation)
	}

	for name, c := range map[string]*client{"gracz": bartek, "gość": a.browser()} {
		if status := c.call("GET", "/api/reports", nil, nil); status < 401 || status > 403 {
			t.Errorf("%s widzi zgłoszenia: status %d", name, status)
		}
	}
	decision := map[string]string{"decision": "upheld", "statement": "Mowa nienawiści, § 3 regulaminu."}
	if status := bartek.call("POST", "/api/reports/1/decision", decision, nil); status != 403 {
		t.Errorf("gracz podjął decyzję: status %d", status)
	}

	var reports []api.Report
	doge.call("GET", "/api/reports", nil, &reports)
	if len(reports) != 1 || reports[0].Content != "Wstrętna obelga" || reports[0].Author != "Bartek" || !reports[0].HasTarget {
		t.Fatalf("lista administratora: %+v", reports)
	}
	if status := doge.call("POST", "/api/reports/1/decision", decision, nil); status != 204 {
		t.Fatalf("decyzja: status %d", status)
	}
	if status := doge.call("POST", "/api/reports/1/decision", decision, nil); status != 409 {
		t.Errorf("druga decyzja: status %d", status)
	}
	if after := room.next("pokój bez wiadomości", func(m message) bool { return m.Type == "snapshot" }); len(after.Messages) != 0 {
		t.Errorf("wiadomość została na ekranie: %+v", after.Messages)
	}
	if l := a.mails.next(t); l.to != "<swiadek@example.pl>" || !strings.Contains(l.body, "usunęliśmy wskazaną treść") ||
		!strings.Contains(l.body, "Mowa nienawiści, § 3 regulaminu.") || !strings.Contains(l.body, "Prezesa Urzędu Komunikacji Elektronicznej") {
		t.Errorf("decyzja e-mailem: %+v", l)
	}

	// Autor, i tylko on, dostaje uzasadnienie i może je zamknąć.
	var removals []api.Removal
	anna.call("GET", "/api/removals", nil, &removals)
	if len(removals) != 0 {
		t.Errorf("uzasadnienie u innej osoby: %+v", removals)
	}
	if status := anna.call("DELETE", "/api/removals/1", nil, nil); status != 404 {
		t.Errorf("cudze uzasadnienie zamknięte: status %d", status)
	}
	bartek.call("GET", "/api/removals", nil, &removals)
	if len(removals) != 1 || !removals[0].Message || removals[0].Statement != decision["statement"] {
		t.Fatalf("uzasadnienie dla autora: %+v", removals)
	}
	if status := bartek.call("DELETE", "/api/removals/1", nil, nil); status != 204 {
		t.Errorf("zamknięcie uzasadnienia: status %d", status)
	}
	bartek.call("GET", "/api/removals", nil, &removals)
	if len(removals) != 0 {
		t.Errorf("uzasadnienie wróciło: %+v", removals)
	}
}

func TestReportedPollIsRemoved(t *testing.T) {
	a := newApp(t)
	anna, doge := a.login("anna"), a.login("doge")
	a.login("bartek")
	poll, other := anna.create(dinner("bartek")), anna.create(dinner("bartek"))
	for _, p := range []api.Poll{poll, other} {
		if status := anna.call("POST", "/api/reports", report(p.Id, "", ""), nil); status != 201 {
			t.Fatalf("zgłoszenie: status %d", status)
		}
	}
	var reports []api.Report
	doge.call("GET", "/api/reports", nil, &reports)
	if len(reports) != 2 || !strings.HasPrefix(reports[0].Content, poll.Title+"\n• ") {
		t.Fatalf("kopia ankiety: %+v", reports)
	}
	doge.call("POST", "/api/reports/1/decision", map[string]string{"decision": "upheld", "statement": "Treść zabroniona."}, nil)
	doge.call("POST", "/api/reports/2/decision", map[string]string{"decision": "rejected", "statement": "Zwykłe pytanie."}, nil)
	if status := anna.call("GET", "/api/polls/"+poll.Id, nil, nil); status != 404 {
		t.Errorf("usunięta ankieta: status %d", status)
	}
	if status := anna.call("GET", "/api/polls/"+other.Id, nil, nil); status != 200 {
		t.Errorf("ankieta z odrzuconego zgłoszenia: status %d", status)
	}
	var removals []api.Removal
	anna.call("GET", "/api/removals", nil, &removals)
	if len(removals) != 1 || removals[0].Message {
		t.Errorf("uzasadnienia: %+v", removals)
	}

	// Po usunięciu konta zostaje samo zgłoszenie, bez powiązania z osobą, a po roku znika i ono.
	if _, err := a.st.EraseUser(t.Context(), "anna", "jti", time.Now()); err != nil {
		t.Fatal(err)
	}
	doge.call("GET", "/api/reports", nil, &reports)
	if len(reports) != 2 || reports[0].Author != "" || reports[1].Author != "" {
		t.Errorf("zgłoszenia po usunięciu konta: %+v", reports)
	}
}

// reportFrom zgłasza treść tak, jakby żądanie przyszło przez Caddy z podanego adresu.
func (a *app) reportFrom(ip string, in map[string]any) int {
	a.t.Helper()
	raw, _ := json.Marshal(in)
	req, _ := http.NewRequest("POST", a.url+"/api/reports", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-For", "1.2.3.4, "+ip)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestReportValidation(t *testing.T) {
	a := newApp(t)
	ip := 0
	for name, change := range map[string]map[string]any{
		"bez miejsca":        {"pollId": ""},
		"bez powodu":         {"reason": "bo tak"},
		"nieznana kategoria": {"category": "nuda"},
		"bez dobrej wiary":   {"goodFaith": false},
		"zły e-mail":         {"email": "ktos@example.pl\r\nBcc: ofiara@example.pl"},
	} {
		in := report("nie-ma-takiej", "", "")
		for k, v := range change {
			in[k] = v
		}
		ip++ // każde zgłoszenie z innego adresu, żeby nie zadziałał limit.
		if status := a.reportFrom(fmt.Sprintf("10.0.1.%d", ip), in); status != 422 {
			t.Errorf("%s: status %d", name, status)
		}
	}
	for i := range 6 {
		want := 201
		if i == 5 {
			want = 429
		}
		if status := a.reportFrom("10.0.0.1", report("nie-ma-takiej", "", "")); status != want {
			t.Errorf("zgłoszenie %d z tego samego adresu: status %d", i+1, status)
		}
	}
}

// Jedna osoba z IPv6 ma miliardy adresów, więc limit na pojedynczy adres nic by nie dał.
func TestReportsFromOneNetworkShareTheLimit(t *testing.T) {
	a := newApp(t)
	accepted := func(ip string, tries int) (n int) {
		for i := range tries {
			if a.reportFrom(fmt.Sprintf(ip, i), report("nie-ma-takiej", "", "")) == 201 {
				n++
			}
		}
		return n
	}
	if n := accepted("2001:db8:1:1::%x", 30); n != 5 {
		t.Errorf("z jednej sieci /64 przyjęto %d zgłoszeń", n)
	}
	if n := accepted("2001:db8:2:%x::1", 60); n != 20 {
		t.Errorf("z jednej puli /48 przyjęto %d zgłoszeń", n)
	}
	if n := accepted("::ffff:10.0.0.%d", 3); n != 3 {
		t.Errorf("trzy adresy IPv4 zapisane jako IPv6: przyjęto %d", n)
	}
	if n := accepted("2001:db8:3:%x::1", 1); n != 1 {
		t.Error("inna sieć też jest zablokowana")
	}
}

func TestReportsDoNotFloodMailboxes(t *testing.T) {
	a := newApp(t)
	send := func(i int, email string) int {
		return a.reportFrom(fmt.Sprintf("10.1.%d.%d", i/250, i%250), report("nie-ma-takiej", "", email))
	}
	for i := range 8 {
		want := 201
		if i >= 5 {
			want = 429
		}
		if status := send(i, fmt.Sprintf("Ofiara+%d@example.pl", i)); status != want {
			t.Errorf("zgłoszenie %d na tę samą skrzynkę: status %d", i+1, status)
		}
	}
	if status := send(8, ""); status != 201 {
		t.Errorf("bez adresu e-mail: status %d", status)
	}
	accepted := 0
	for i := range 30 {
		if send(10+i, fmt.Sprintf("osoba%d@example.pl", i)) == 201 {
			accepted++
		}
	}
	if accepted != 15 { // 20 potwierdzeń łącznie, 5 poszło wyżej
		t.Errorf("przyjęto %d adresów", accepted)
	}
	got := map[string]int{}
	for range 30 {
		got[a.mails.next(t).to]++
	}
	select {
	case extra := <-a.mails.letters:
		t.Errorf("nadmiarowy list: %+v", extra)
	case <-time.After(300 * time.Millisecond):
	}
	if got["<kontakt@example.pl>"] != 10 {
		t.Errorf("listy do administratora: %d", got["<kontakt@example.pl>"])
	}
}

func TestOldestOpenReportStaysOnTop(t *testing.T) {
	a := newApp(t)
	doge := a.login("doge")
	if status := a.reportFrom("10.0.0.1", report("pierwsze", "", "")); status != 201 {
		t.Fatal(status)
	}
	for range 499 {
		if _, err := a.st.InsertReport(t.Context(), db.InsertReportParams{Category: "spam", Reason: "zalew", Location: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	var reports []api.Report
	doge.must(200, "GET", "/api/reports", nil, &reports)
	if len(reports) != 500 || reports[0].Number != 1 {
		t.Errorf("widać %d zgłoszeń, na górze nr %d", len(reports), reports[0].Number)
	}
}

func TestOldReportsAreDeleted(t *testing.T) {
	a := newApp(t)
	for _, decided := range []time.Time{time.Now().AddDate(0, -13, 0), time.Now().AddDate(0, -11, 0)} {
		number, err := a.st.InsertReport(t.Context(), db.InsertReportParams{Category: "spam", Reason: "x", Location: "x"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.st.DB.Exec("UPDATE reports SET decision = 'rejected', decided_at = ? WHERE number = ?", decided.UnixMilli(), number); err != nil {
			t.Fatal(err)
		}
	}
	if err := moderation.New(a.st, nil, nil, "").CleanUp(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows, err := a.st.ListReports(t.Context())
	if err != nil || len(rows) != 1 || rows[0].Report.Number != 2 {
		t.Errorf("po sprzątaniu: %+v, %v", rows, err)
	}
}
