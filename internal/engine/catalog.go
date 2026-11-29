package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/ssge/workflow/db/store"
	"github.com/ssge/workflow/internal/application"
)

type catalogCursor struct {
	ProcessKey string `json:"processKey"`
}

func (e *Engine) ListDefinitions(ctx context.Context, limit int, cursor string) (application.Page[application.Definition], error) {
	page := application.Page[application.Definition]{Items: []application.Definition{}}
	if limit == 0 {
		limit = 50
	}
	var after catalogCursor
	if limit < 1 || limit > 200 || (cursor != "" && (!decodeCursor(cursor, &after) || !validKey(after.ProcessKey))) {
		return page, serviceError(400, "INVALID_REQUEST", "invalid definition list parameters")
	}
	var entries []store.CatalogEntry
	err := e.store.ReadSnapshot(ctx, func(tx store.Tx) error {
		var err error
		entries, err = tx.ListCatalog(after.ProcessKey, limit+1)
		return err
	})
	if err != nil {
		return application.Page[application.Definition]{}, unavailable()
	}
	if len(entries) > limit {
		entries = entries[:limit]
		next := encodeCursor(catalogCursor{ProcessKey: entries[limit-1].Head.ProcessKey})
		page.NextCursor = &next
	}
	for _, entry := range entries {
		page.Items = append(page.Items, application.Definition{
			ProcessKey: entry.Head.ProcessKey, ProcessName: displayName(entry.ProcessName),
			CurrentVersion: entry.Head.Version, PublishedAt: time.UnixMilli(entry.CreatedAt).UTC(),
		})
	}
	return page, nil
}

// displayName maps an absent or blank BPMN process name to null.
func displayName(name string) *string {
	if strings.TrimSpace(name) == "" {
		return nil
	}
	return &name
}

func (e *Engine) GetDefinitionSource(ctx context.Context, key string, version int64) (application.DefinitionSource, error) {
	if !validKey(key) || version < 1 {
		return application.DefinitionSource{}, serviceError(400, "INVALID_REQUEST", "invalid definition version")
	}
	var definition store.Definition
	err := e.store.ReadSnapshot(ctx, func(tx store.Tx) error {
		var err error
		definition, err = tx.GetDefinition(store.DefinitionRef{ProcessKey: key, Version: version})
		return err
	})
	if err != nil {
		return application.DefinitionSource{}, readError(err, "definition version not found")
	}
	var sources []struct{ Name, Content string }
	if err := json.Unmarshal([]byte(definition.Sources), &sources); err != nil {
		return application.DefinitionSource{}, unavailable()
	}
	for _, source := range sources {
		if strings.HasSuffix(source.Name, ".bpmn") {
			return application.DefinitionSource{
				ProcessKey: key, Version: version, FileName: source.Name, BPMNXML: source.Content,
			}, nil
		}
	}
	return application.DefinitionSource{}, unavailable()
}

var positionOrder = map[string]int{
	application.PositionWaitTask: 0, application.PositionWaitMessage: 1,
	application.PositionWaitJoin: 2, application.PositionReady: 3,
}

func (e *Engine) GetPositions(ctx context.Context, id string) (application.Positions, error) {
	var instance store.Instance
	var incident *string
	var live []store.LivePosition
	err := e.store.ReadSnapshot(ctx, func(tx store.Tx) error {
		var err error
		if instance, err = tx.GetInstance(id); err != nil {
			return err
		}
		if instance.Status == store.InstanceIncident {
			current, err := tx.GetCurrentIncident(instance.ID)
			if err != nil {
				return err
			}
			incident = &current.ElementID
		}
		if instance.Status == store.InstanceCompleted {
			return nil
		}
		live, err = tx.ListLivePositions(instance.ID)
		return err
	})
	if err != nil {
		return application.Positions{}, readError(err, "instance not found")
	}
	counts := map[application.Position]int64{}
	for _, position := range live {
		state := application.PositionReady
		switch {
		case position.OpenTask:
			state = application.PositionWaitTask
		case position.ActiveSubscription:
			state = application.PositionWaitMessage
		case position.ParkedAtJoin:
			state = application.PositionWaitJoin
		}
		counts[application.Position{ElementID: position.ElementID, State: state}]++
	}
	positions := make([]application.Position, 0, len(counts))
	for position, count := range counts {
		position.Count = count
		positions = append(positions, position)
	}
	slices.SortFunc(positions, func(a, b application.Position) int {
		return cmp.Or(strings.Compare(a.ElementID, b.ElementID), positionOrder[a.State]-positionOrder[b.State])
	})
	return application.Positions{
		InstanceID: instance.ID, ProcessKey: instance.Ref.ProcessKey, Version: instance.Ref.Version,
		Revision: instance.Revision, Status: string(instance.Status), IncidentElementID: incident,
		Positions: positions,
	}, nil
}

// taskCursor extends the R1 cursor; zero extensions keep the R1 spelling.
// DueAt is the last row's deadline under dueAsc, absent in the undated bucket.
type taskCursor struct {
	InstanceID string `json:"instanceId"`
	ElementID  string `json:"elementId,omitempty"`
	Status     string `json:"status"`
	Sort       string `json:"sort,omitempty"`
	DueFrom    *int64 `json:"dueFrom,omitempty"`
	DueBefore  *int64 `json:"dueBefore,omitempty"`
	HasDueAt   *bool  `json:"hasDueAt,omitempty"`
	CreatedAt  int64  `json:"createdAt"`
	DueAt      *int64 `json:"dueAt,omitempty"`
	TaskID     string `json:"taskId"`
}

// dueBound rounds up to whole milliseconds, the precision of stored
// deadlines, so inclusive and exclusive bounds keep their meaning.
func dueBound(at *time.Time) *int64 {
	if at == nil {
		return nil
	}
	ms := at.UnixMilli()
	if at.Sub(time.UnixMilli(ms)) > 0 {
		ms++
	}
	return &ms
}

func equalPointer[T comparable](a, b *T) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

func (e *Engine) ListTaskInbox(ctx context.Context, filter application.TaskFilter, limit int, cursor string) (application.Page[application.TaskSummary], error) {
	page := application.Page[application.TaskSummary]{Items: []application.TaskSummary{}}
	if limit == 0 {
		limit = 50
	}
	status := cmp.Or(filter.Status, string(store.TaskOpen))
	sort := filter.Sort
	if sort == string(store.TaskCreatedAsc) {
		sort = ""
	}
	dueFrom, dueBefore := dueBound(filter.DueFrom), dueBound(filter.DueBefore)
	if limit < 1 || limit > 200 ||
		(status != string(store.TaskOpen) && status != string(store.TaskCompleted) && status != string(store.TaskCancelled)) ||
		(sort != "" && sort != string(store.TaskCreatedDesc) && sort != string(store.TaskDueAsc)) ||
		(filter.DueFrom != nil && filter.DueBefore != nil && !filter.DueFrom.Before(*filter.DueBefore)) ||
		(filter.HasDueAt != nil && !*filter.HasDueAt && (dueFrom != nil || dueBefore != nil)) {
		return page, serviceError(400, "INVALID_REQUEST", "invalid task list parameters")
	}
	query := store.TaskQuery{
		InstanceID: filter.InstanceID, ElementID: filter.ElementID, Status: status, Sort: store.TaskSort(sort),
		DueFrom: dueFrom, DueBefore: dueBefore, HasDueAt: filter.HasDueAt, Limit: limit + 1,
	}
	if cursor != "" {
		var decoded taskCursor
		if !decodeCursor(cursor, &decoded) || decoded.TaskID == "" ||
			decoded.InstanceID != filter.InstanceID || decoded.ElementID != filter.ElementID ||
			decoded.Status != status || decoded.Sort != sort || !equalPointer(decoded.DueFrom, dueFrom) ||
			!equalPointer(decoded.DueBefore, dueBefore) || !equalPointer(decoded.HasDueAt, filter.HasDueAt) ||
			(decoded.DueAt != nil && sort != string(store.TaskDueAsc)) {
			return page, serviceError(400, "INVALID_REQUEST", "task cursor does not match filters")
		}
		query.After = &store.TaskKey{CreatedAt: decoded.CreatedAt, DueAt: decoded.DueAt, ID: decoded.TaskID}
	}
	var records []store.TaskRecord
	err := e.store.ReadSnapshot(ctx, func(tx store.Tx) error {
		var err error
		records, err = tx.ListUserTasks(query)
		return err
	})
	if err != nil {
		if errors.Is(err, store.ErrInvalidArgument) {
			return page, serviceError(400, "INVALID_REQUEST", "invalid task list parameters")
		}
		return application.Page[application.TaskSummary]{}, unavailable()
	}
	if len(records) > limit {
		records = records[:limit]
		last := records[len(records)-1]
		next := taskCursor{
			InstanceID: filter.InstanceID, ElementID: filter.ElementID, Status: status, Sort: sort,
			DueFrom: dueFrom, DueBefore: dueBefore, HasDueAt: filter.HasDueAt,
			CreatedAt: last.Task.CreatedAt, TaskID: last.Task.ID,
		}
		if sort == string(store.TaskDueAsc) {
			next.DueAt = last.DueAt
		}
		encoded := encodeCursor(next)
		page.NextCursor = &encoded
	}
	for _, record := range records {
		task := record.Task
		summary := application.TaskSummary{
			TaskID: task.ID, InstanceID: record.Instance.ID, ElementID: record.ElementID,
			ProcessKey: record.Instance.Ref.ProcessKey, ProcessName: displayName(record.ProcessName),
			Version: record.Instance.Ref.Version, Status: string(task.Status),
			CreatedAt: time.UnixMilli(task.CreatedAt).UTC(),
		}
		if record.DueAt != nil {
			due := time.UnixMilli(*record.DueAt).UTC()
			summary.DueAt = &due
		}
		page.Items = append(page.Items, summary)
	}
	return page, nil
}
