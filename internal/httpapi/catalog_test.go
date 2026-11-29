package httpapi

import (
	"context"

	"github.com/ssge/workflow/internal/application"
)

// Keep the R1 fakes compatible with the R2c application.Service additions.
func (*fakeService) ListDefinitions(context.Context, int, string) (application.Page[application.Definition], error) {
	return application.Page[application.Definition]{}, nil
}

func (*fakeService) GetDefinitionSource(context.Context, string, int64) (application.DefinitionSource, error) {
	return application.DefinitionSource{}, nil
}

func (*fakeService) GetPositions(context.Context, string) (application.Positions, error) {
	return application.Positions{}, nil
}

func (s *fakeService) ListTaskInbox(ctx context.Context, filter application.TaskFilter, limit int, cursor string) (application.Page[application.TaskSummary], error) {
	return s.ListTasks(ctx, filter.InstanceID, filter.Status, limit, cursor)
}
