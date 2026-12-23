package server

import (
	"time"

	"github.com/Sekanko/VeniceVote/internal/room"
)

const (
	TestReturnGrace  = 400 * time.Millisecond
	TestArrivalGrace = 2 * time.Second
)

func init() {
	tuneHub = func(h *room.Hub) {
		h.ReturnGrace, h.ArrivalGrace, h.RecheckEvery = TestReturnGrace, TestArrivalGrace, 100*time.Millisecond
	}
}
