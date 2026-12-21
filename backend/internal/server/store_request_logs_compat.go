package server

func (s *GormStore) QueryRequestLogs(query RequestLogQuery) (RequestLogPage, error) {
	summary, err := s.QueryRequestLogSummary(query)
	if err != nil {
		return RequestLogPage{}, err
	}
	total := summary.All
	switch query.Status {
	case "ok":
		total = summary.OK
	case "error":
		total = summary.Error
	}
	page, err := s.queryRequestLogPage(query, total)
	if err != nil {
		return RequestLogPage{}, err
	}
	page.Summary = summary
	return page, nil
}
