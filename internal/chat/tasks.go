package chat

import (
	"context"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

const taskDateLayout = "2006-01-02"

type ChannelTask struct {
	ID        uuid.UUID `json:"id"`
	ChannelID uuid.UUID `json:"channel_id"`
	CreatedBy uuid.UUID `json:"created_by"`
	Title     string    `json:"title"`
	StartDate string    `json:"start_date"`
	EndDate   string    `json:"end_date"`
	Status    string    `json:"status"`
	CanEdit   bool      `json:"can_edit"`
}

type ChannelTaskList struct {
	Tasks     []ChannelTask `json:"tasks"`
	CanCreate bool          `json:"can_create"`
}

type ChannelTaskFields struct {
	Title     *string
	StartDate *string
	EndDate   *string
	Status    *string
}

type ChannelTaskStore interface {
	ListChannelTasks(ctx context.Context, channelID uuid.UUID) ([]ChannelTask, error)
	CreateChannelTask(ctx context.Context, task ChannelTask) (ChannelTask, error)
	GetChannelTask(ctx context.Context, channelID, taskID uuid.UUID) (ChannelTask, error)
	UpdateChannelTask(ctx context.Context, channelID, taskID uuid.UUID, fields ChannelTaskFields) (ChannelTask, error)
	DeleteChannelTask(ctx context.Context, channelID, taskID uuid.UUID) error
}

func (s *Service) taskAccess(ctx context.Context, userID, channelID uuid.UUID) (Access, error) {
	channel, err := s.store.GetChannel(ctx, userID, channelID)
	if err != nil {
		return Access{}, err
	}
	if channel.Type != ChannelTypeText || channel.GuildID == nil {
		return Access{}, ErrNotFound
	}
	access, err := s.store.GetAccess(ctx, *channel.GuildID, userID)
	if err != nil {
		return Access{}, err
	}
	if !access.Has(PermViewChannel) {
		return Access{}, ErrNotFound
	}
	return access, nil
}

func canEditChannelTask(access Access, userID, creatorID uuid.UUID) bool {
	return access.Has(PermManageChannels) || (creatorID == userID && access.Has(PermSendMessages))
}

func (s *Service) ListChannelTasks(ctx context.Context, userID, channelID uuid.UUID) (ChannelTaskList, error) {
	access, err := s.taskAccess(ctx, userID, channelID)
	if err != nil {
		return ChannelTaskList{}, err
	}
	tasks, err := s.store.ListChannelTasks(ctx, channelID)
	if err != nil {
		return ChannelTaskList{}, err
	}
	if tasks == nil {
		tasks = []ChannelTask{}
	}
	for i := range tasks {
		tasks[i].CanEdit = canEditChannelTask(access, userID, tasks[i].CreatedBy)
	}
	return ChannelTaskList{Tasks: tasks, CanCreate: access.Has(PermSendMessages)}, nil
}

func (s *Service) CreateChannelTask(ctx context.Context, userID, channelID uuid.UUID, fields ChannelTaskFields) (ChannelTask, error) {
	access, err := s.taskAccess(ctx, userID, channelID)
	if err != nil {
		return ChannelTask{}, err
	}
	if !access.Has(PermSendMessages) {
		return ChannelTask{}, ErrForbidden
	}
	if err := validateChannelTaskFields(&fields, true); err != nil {
		return ChannelTask{}, err
	}
	id, err := newUUIDv7()
	if err != nil {
		return ChannelTask{}, err
	}
	row, err := s.store.CreateChannelTask(ctx, ChannelTask{
		ID: id, ChannelID: channelID, CreatedBy: userID, Title: *fields.Title,
		StartDate: *fields.StartDate, EndDate: *fields.EndDate, Status: *fields.Status,
	})
	if err != nil {
		return ChannelTask{}, err
	}
	row.CanEdit = true
	return row, nil
}

func (s *Service) ensureCanEditChannelTask(ctx context.Context, userID, channelID, taskID uuid.UUID) error {
	access, err := s.taskAccess(ctx, userID, channelID)
	if err != nil {
		return err
	}
	task, err := s.store.GetChannelTask(ctx, channelID, taskID)
	if err != nil {
		return err
	}
	if !canEditChannelTask(access, userID, task.CreatedBy) {
		return ErrForbidden
	}
	return nil
}

func (s *Service) UpdateChannelTask(ctx context.Context, userID, channelID, taskID uuid.UUID, fields ChannelTaskFields) (ChannelTask, error) {
	if err := s.ensureCanEditChannelTask(ctx, userID, channelID, taskID); err != nil {
		return ChannelTask{}, err
	}
	if err := validateChannelTaskFields(&fields, false); err != nil {
		return ChannelTask{}, err
	}
	row, err := s.store.UpdateChannelTask(ctx, channelID, taskID, fields)
	if err != nil {
		return ChannelTask{}, err
	}
	row.CanEdit = true
	return row, nil
}

func (s *Service) DeleteChannelTask(ctx context.Context, userID, channelID, taskID uuid.UUID) error {
	if err := s.ensureCanEditChannelTask(ctx, userID, channelID, taskID); err != nil {
		return err
	}
	return s.store.DeleteChannelTask(ctx, channelID, taskID)
}

func invalidTaskDateOrder() error {
	return &ValidationError{Field: "end_date", Message: "must be on or after start_date"}
}

func validTaskDate(value string) bool {
	date, err := time.Parse(taskDateLayout, value)
	return err == nil && date.Year() >= 1 && date.Format(taskDateLayout) == value
}

func validateChannelTaskFields(fields *ChannelTaskFields, required bool) error {
	if required && (fields.Title == nil || fields.StartDate == nil || fields.EndDate == nil || fields.Status == nil) {
		return &ValidationError{Field: "body", Message: "title, start_date, end_date and status are required"}
	}
	if fields.Title == nil && fields.StartDate == nil && fields.EndDate == nil && fields.Status == nil {
		return &ValidationError{Field: "body", Message: "must contain at least one field"}
	}
	if fields.Title != nil {
		title := strings.TrimSpace(*fields.Title)
		if n := utf8.RuneCountInString(title); n < 1 || n > 120 {
			return &ValidationError{Field: "title", Message: "must contain 1 to 120 characters"}
		}
		if strings.ContainsFunc(title, unicode.IsControl) {
			return &ValidationError{Field: "title", Message: "must not contain control characters"}
		}
		fields.Title = &title
	}
	if fields.StartDate != nil && !validTaskDate(*fields.StartDate) {
		return &ValidationError{Field: "start_date", Message: "must be a valid date in YYYY-MM-DD format"}
	}
	if fields.EndDate != nil && !validTaskDate(*fields.EndDate) {
		return &ValidationError{Field: "end_date", Message: "must be a valid date in YYYY-MM-DD format"}
	}
	if fields.StartDate != nil && fields.EndDate != nil && *fields.StartDate > *fields.EndDate {
		return invalidTaskDateOrder()
	}
	if fields.Status != nil {
		switch *fields.Status {
		case "TODO", "IN_PROGRESS", "DONE":
		default:
			return &ValidationError{Field: "status", Message: "must be TODO, IN_PROGRESS or DONE"}
		}
	}
	return nil
}
