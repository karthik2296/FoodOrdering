package api

import (
	"net/http"

	"github.com/karthik2296/FoodOrdering/internal/store"
)

func (s *Server) listFAQs(r *http.Request) (int, any, error) {
	p, err := page(r)
	if err != nil {
		return 0, nil, err
	}
	list, err := s.store.ListFAQs(r.Context(), p)
	return http.StatusOK, list, err
}

func (s *Server) askFAQ(r *http.Request) (int, any, error) {
	in, err := decode[struct {
		Question string `json:"question"`
	}](r)
	if err != nil {
		return 0, nil, err
	}
	if err := text("question", &in.Question, 1, 500); err != nil {
		return 0, nil, err
	}
	reply, err := s.store.AskFAQ(r.Context(), in.Question)
	return http.StatusOK, reply, err
}

func decodeFAQ(r *http.Request, create bool) (store.FAQInput, error) {
	in, err := decode[store.FAQInput](r)
	if err != nil {
		return in, err
	}
	return in, firstError(
		optional("question", in.Question, create, 1, 300),
		optional("answer", in.Answer, create, 1, 2000),
		optional("keywords", in.Keywords, false, 0, 500),
	)
}

func (s *Server) createFAQ(r *http.Request, _ store.User) (int, any, error) {
	in, err := decodeFAQ(r, true)
	if err != nil {
		return 0, nil, err
	}
	v, err := s.store.CreateFAQ(r.Context(), in)
	return http.StatusCreated, v, err
}

func (s *Server) updateFAQ(r *http.Request, _ store.User) (int, any, error) {
	id, err := pathID(r)
	if err != nil {
		return 0, nil, err
	}
	in, err := decodeFAQ(r, false)
	if err != nil {
		return 0, nil, err
	}
	v, err := s.store.UpdateFAQ(r.Context(), id, in)
	return http.StatusOK, v, err
}

func (s *Server) deleteFAQ(r *http.Request, _ store.User) (int, any, error) {
	id, err := pathID(r)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusNoContent, nil, s.store.DeleteFAQ(r.Context(), id)
}
