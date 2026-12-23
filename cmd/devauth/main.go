// Command devauth to zastępczy serwer logowania do pracy lokalnej, gdy nie chcesz uruchamiać SekankoAuth.
// Nie wdrażaj go: wpuszcza każdego bez hasła. Dlatego słucha tylko na 127.0.0.1.
package main

import (
	"log"
	"net/http"

	"github.com/Sekanko/VeniceVote/internal/oidctest"
)

func main() {
	users := []oidctest.User{
		{ID: "00000000-0000-4000-8000-000000000001", Name: "Anna Contarini"},
		{ID: "00000000-0000-4000-8000-000000000002", Name: "Bartek Dandolo"},
		{ID: "00000000-0000-4000-8000-000000000003", Name: "Celina Łoredan"},
		{ID: "00000000-0000-4000-8000-000000000004", Name: "Dawid Mocenigo"},
	}
	log.Println("zastępcze logowanie: http://localhost:8090")
	log.Fatal(http.ListenAndServe("127.0.0.1:8090", oidctest.New("http://localhost:8090", "venicevote", "venicevote-secret", users...)))
}
