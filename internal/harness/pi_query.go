package harness

import (
	"context"
	"errors"
	"fmt"
	"github.com/google/uuid"
)

func (p *PiSession) Query(ctx context.Context, command string) (Object, error) {
	id := "query-" + uuid.NewString()
	reply := make(chan Object, 1)
	p.queries.Store(id, reply)
	defer p.queries.Delete(id)
	if err := p.write(Object{"id": id, "type": command}); err != nil {
		return nil, err
	}
	select {
	case m := <-reply:
		if m["success"] != true {
			return nil, fmt.Errorf("Pi %s: %s", command, StringAt(m, "error"))
		}
		return ObjectAt(m, "data"), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.done:
		return nil, errors.New("Pi disconnected")
	}
}
