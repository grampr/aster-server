package chat

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const channelTaskColumns = `id, channel_id, created_by, title, to_char(start_date, 'YYYY-MM-DD'), to_char(end_date, 'YYYY-MM-DD'), status`

func readChannelTask(row pgx.Row) (task ChannelTask, err error) {
	err = row.Scan(&task.ID, &task.ChannelID, &task.CreatedBy, &task.Title, &task.StartDate, &task.EndDate, &task.Status)
	return task, err
}

func taskStoreError(operation string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var postgresErr *pgconn.PgError
	if errors.As(err, &postgresErr) {
		if postgresErr.Code == "23514" && postgresErr.ConstraintName == "channel_tasks_date_order" {
			return invalidTaskDateOrder()
		}
		if postgresErr.Code == "23503" {
			return ErrNotFound
		}
	}
	return fmt.Errorf("%s channel task: %w", operation, err)
}

func (s *PostgresStore) ListChannelTasks(ctx context.Context, channelID uuid.UUID) ([]ChannelTask, error) {
	rows, err := s.pool.Query(ctx, `
        SELECT `+channelTaskColumns+`
        FROM channel_tasks
        WHERE channel_id = $1
        ORDER BY start_date, id`, channelID)
	if err != nil {
		return nil, taskStoreError("list", err)
	}
	defer rows.Close()
	tasks := make([]ChannelTask, 0)
	for rows.Next() {
		task, err := readChannelTask(rows)
		if err != nil {
			return nil, taskStoreError("scan", err)
		}
		tasks = append(tasks, task)
	}
	return tasks, taskStoreError("list", rows.Err())
}

func (s *PostgresStore) GetChannelTask(ctx context.Context, channelID, taskID uuid.UUID) (ChannelTask, error) {
	task, err := readChannelTask(s.pool.QueryRow(ctx, `SELECT `+channelTaskColumns+`
        FROM channel_tasks WHERE channel_id = $1 AND id = $2`, channelID, taskID))
	return task, taskStoreError("get", err)
}

func (s *PostgresStore) CreateChannelTask(ctx context.Context, input ChannelTask) (ChannelTask, error) {
	task, err := readChannelTask(s.pool.QueryRow(ctx, `INSERT INTO channel_tasks
        (id, channel_id, created_by, title, start_date, end_date, status)
        VALUES ($1, $2, $3, $4, $5::text::date, $6::text::date, $7)
        RETURNING `+channelTaskColumns,
		input.ID, input.ChannelID, input.CreatedBy, input.Title, input.StartDate, input.EndDate, input.Status))
	return task, taskStoreError("create", err)
}

func (s *PostgresStore) UpdateChannelTask(ctx context.Context, channelID, taskID uuid.UUID, fields ChannelTaskFields) (ChannelTask, error) {
	// The constraint validates the final pair of dates in the same operation as
	// the update, so concurrent partial edits cannot store an invalid date range.
	task, err := readChannelTask(s.pool.QueryRow(ctx, `UPDATE channel_tasks
        SET title = COALESCE($3, title), start_date = COALESCE($4::text::date, start_date),
            end_date = COALESCE($5::text::date, end_date), status = COALESCE($6, status)
        WHERE channel_id = $1 AND id = $2 RETURNING `+channelTaskColumns,
		channelID, taskID, fields.Title, fields.StartDate, fields.EndDate, fields.Status))
	return task, taskStoreError("update", err)
}

func (s *PostgresStore) DeleteChannelTask(ctx context.Context, channelID, taskID uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM channel_tasks WHERE channel_id = $1 AND id = $2`, channelID, taskID)
	if err != nil {
		return taskStoreError("delete", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
