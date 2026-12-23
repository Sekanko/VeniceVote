// Command devauth to zastępczy serwer logowania do pracy lokalnej, gdy nie chcesz uruchamiać SekankoAuth.
// Nie wdrażaj go: wpuszcza każdego bez hasła. Dlatego domyślnie słucha tylko na 127.0.0.1.
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"

	"github.com/Sekanko/VeniceVote/internal/oidctest"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8090", "adres nasłuchu")
	extra := flag.Int("players", 200, "ilu dodatkowych graczy utworzyć dla testu obciążenia")
	flag.Parse()

	users := []oidctest.User{
		{ID: playerID(1), Name: "Anna Contarini"},
		{ID: playerID(2), Name: "Bartek Dandolo"},
		{ID: playerID(3), Name: "Celina Łoredan"},
		{ID: playerID(4), Name: "Dawid Mocenigo"},
	}
	for n := range *extra {
		users = append(users, oidctest.User{ID: playerID(1000 + n), Name: fmt.Sprintf("Gracz %03d", n+1)})
	}
	log.Println("zastępcze logowanie: http://localhost:8090")
	log.Fatal(http.ListenAndServe(*addr, oidctest.New("http://localhost:8090", "venicevote", "venicevote-secret", users...)))
}

func playerID(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }
