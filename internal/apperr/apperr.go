// Package apperr to błędy, które wolno pokazać klientowi API.
package apperr

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
)

// Error ma stały kod dla klienta i polski komunikat dla człowieka.
type Error struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

var (
	Unauthenticated = &Error{http.StatusUnauthorized, "unauthenticated", "Zaloguj się, aby kontynuować."}
	NotFound        = &Error{http.StatusNotFound, "not_found", "Nie znaleziono."}
	TooMany         = &Error{http.StatusTooManyRequests, "too_many_requests", "Za dużo zapytań. Spróbuj za chwilę."}
)

func Invalid(message string) *Error {
	return &Error{http.StatusUnprocessableEntity, "invalid", message}
}

func Conflict(code, message string) *Error {
	return &Error{http.StatusConflict, code, message}
}

// From zamienia dowolny błąd na bezpieczny dla klienta. Nieznane błędy trafiają tylko do logu.
func From(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	slog.Error("błąd wewnętrzny", "err", err)
	return &Error{http.StatusInternalServerError, "internal", "Coś poszło nie tak. Spróbuj ponownie."}
}

func Write(w http.ResponseWriter, err error) {
	e := From(err)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(e.Status)
	_ = json.NewEncoder(w).Encode(e)
}
