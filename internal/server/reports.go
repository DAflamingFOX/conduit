package server

import "net/http"

func (s *Server) jobReport(r *http.Request) (any, error) {
	id, err := resourceID(r)
	if err != nil {
		return nil, err
	}
	return s.db.JobReport(id)
}
