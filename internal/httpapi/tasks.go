package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/grampr/aster-server/internal/chat"
)

// Optional fields distinguish an omitted PATCH property from explicit JSON
// null, which is never a valid value for a task property.
type taskString struct{ value *string }

func (s *taskString) UnmarshalJSON(data []byte) error {
	if err := json.Unmarshal(data, &s.value); err != nil {
		return err
	}
	if s.value == nil {
		return errors.New("channel task fields cannot be null")
	}
	return nil
}

type taskRequest struct {
	Title     taskString `json:"title"`
	StartDate taskString `json:"start_date"`
	EndDate   taskString `json:"end_date"`
	Status    taskString `json:"status"`
}

func (s *Server) taskFields(writer http.ResponseWriter, request *http.Request) (chat.ChannelTaskFields, bool) {
	var body *taskRequest
	if err := decodeJSON(writer, request, &body); err != nil || body == nil {
		s.writeError(writer, request, http.StatusBadRequest, "INVALID_REQUEST", "Request body is invalid", err)
		return chat.ChannelTaskFields{}, false
	}
	return chat.ChannelTaskFields{Title: body.Title.value, StartDate: body.StartDate.value, EndDate: body.EndDate.value, Status: body.Status.value}, true
}

func (s *Server) taskIDs(writer http.ResponseWriter, request *http.Request) (channelID, taskID uuid.UUID, ok bool) {
	channelID, ok = s.pathID(writer, request, "channel_id")
	if ok {
		taskID, ok = s.pathID(writer, request, "task_id")
	}
	return channelID, taskID, ok
}

func (s *Server) listChannelTasks(writer http.ResponseWriter, request *http.Request) {
	user, ok := s.chatUser(writer, request, "channel_tasks_list")
	if !ok {
		return
	}
	channelID, ok := s.pathID(writer, request, "channel_id")
	if !ok {
		return
	}
	page, err := s.chat.ListChannelTasks(request.Context(), user.ID, channelID)
	if err != nil {
		s.handleChatError(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, page)
}

func (s *Server) createChannelTask(writer http.ResponseWriter, request *http.Request) {
	user, ok := s.chatUser(writer, request, "channel_tasks_create")
	if !ok {
		return
	}
	channelID, ok := s.pathID(writer, request, "channel_id")
	if !ok {
		return
	}
	fields, ok := s.taskFields(writer, request)
	if !ok {
		return
	}
	task, err := s.chat.CreateChannelTask(request.Context(), user.ID, channelID, fields)
	if err != nil {
		s.handleChatError(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusCreated, task)
}

func (s *Server) updateChannelTask(writer http.ResponseWriter, request *http.Request) {
	user, ok := s.chatUser(writer, request, "channel_tasks_update")
	if !ok {
		return
	}
	channelID, taskID, ok := s.taskIDs(writer, request)
	if !ok {
		return
	}
	fields, ok := s.taskFields(writer, request)
	if !ok {
		return
	}
	task, err := s.chat.UpdateChannelTask(request.Context(), user.ID, channelID, taskID, fields)
	if err != nil {
		s.handleChatError(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, task)
}

func (s *Server) deleteChannelTask(writer http.ResponseWriter, request *http.Request) {
	user, ok := s.chatUser(writer, request, "channel_tasks_delete")
	if !ok {
		return
	}
	channelID, taskID, ok := s.taskIDs(writer, request)
	if !ok {
		return
	}
	if err := s.chat.DeleteChannelTask(request.Context(), user.ID, channelID, taskID); err != nil {
		s.handleChatError(writer, request, err)
		return
	}
	writer.WriteHeader(http.StatusNoContent)
}
