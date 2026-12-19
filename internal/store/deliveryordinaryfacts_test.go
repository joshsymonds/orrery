//go:build orrery_private_delivery

package store

import (
	"testing"
	"time"
)

// A Director can work several Designs. Its newest judgment alone cannot
// close the whole session or provide the session title.
func TestOrdinaryDeliverySharedDirectorNeedsIndependentClosure(t *testing.T) {
	requireOrdinary(t)
	t.Parallel()
	s := graphStore(t)
	ctx := t.Context()
	facts, ok, err := s.OrdinaryConversation(ctx, "writer")
	if err != nil || !ok || facts.Design != graphDesignID {
		t.Fatalf("single Design: %+v %t %v", facts, ok, err)
	}
	other := Design{ID: "second-design", Title: "A second design", Conversation: "writer", Created: time.Unix(200, 0)}
	if err = s.CreateDesign(ctx, other); err != nil {
		t.Fatal(err)
	}
	if facts, ok, err = s.OrdinaryConversation(ctx, "writer"); err != nil || ok {
		t.Fatalf("used one Design to close a shared session: %+v %t %v", facts, ok, err)
	}
}
