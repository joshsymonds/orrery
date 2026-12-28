package delivery

import (
	"context"
	"fmt"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// OpenDesignOrigins keeps the conversation available even before agreement
// or transfer to the original Director. Only the current snapshot is needed.
func OpenDesignOrigins(ctx context.Context, db *store.Store) (map[string]bool, error) {
	ids, err := db.OpenDeliveryIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list open Designs: %w", err)
	}
	origins := make(map[string]bool)
	for _, id := range ids {
		if reserved(id) {
			continue
		}
		row, found, readErr := db.Delivery(ctx, id)
		if readErr != nil {
			return nil, fmt.Errorf("read Design %s: %w", id, readErr)
		}
		if !found || row.Closed {
			continue
		}
		record := new(v1.DeliveryRecord)
		if err = proto.Unmarshal(row.Data, record); err != nil {
			return nil, fmt.Errorf("decode Design %s: %w", id, err)
		}
		if record.Conversation != "" {
			origins[record.Conversation] = true
		}
	}
	return origins, nil
}
