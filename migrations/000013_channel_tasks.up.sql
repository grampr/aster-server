CREATE TABLE channel_tasks (
    id UUID PRIMARY KEY,
    channel_id UUID NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    created_by UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    title TEXT NOT NULL CHECK (char_length(title) BETWEEN 1 AND 120),
    start_date DATE NOT NULL,
    end_date DATE NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('TODO', 'IN_PROGRESS', 'DONE')),
    CONSTRAINT channel_tasks_date_order CHECK (start_date <= end_date)
);

CREATE INDEX channel_tasks_channel_date_idx ON channel_tasks (channel_id, start_date, id);
