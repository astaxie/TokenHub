package server

func (s *GormStore) QueryRequestLogs(query RequestLogQuery) (RequestLogPage, error) {
	summary, err := s.QueryRequestLogSummary(query)
	if err != nil {
		return RequestLogPage{}, err
	}
	page, err := s.QueryRequestLogPage(query)
	if err != nil {
		return RequestLogPage{}, err
	}
	page.Summary = summary
	return page, nil
}
