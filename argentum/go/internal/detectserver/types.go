package detectserver

// CheckResult represents the outcome of a single detection probe on a mock website.
type CheckResult struct {
	Name     string `json:"name"`
	Passed   bool   `json:"passed"`
	Detail   string `json:"detail"`
	Expected string `json:"expected,omitempty"`
	Actual   string `json:"actual,omitempty"`
}

// SuiteReport is assigned to window.__DETECTION_RESULT__ by every mock detection page.
type SuiteReport struct {
	Suite  string         `json:"suite"`
	Done   bool           `json:"done"`
	Passed bool           `json:"passed"`
	Checks []CheckResult  `json:"checks"`
	Meta   map[string]any `json:"meta,omitempty"`
}

