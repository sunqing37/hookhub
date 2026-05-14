package bugly

// Evaluator decides whether a single CrashData entry crosses the alert
// threshold. Either dimension hitting its threshold is enough to fire.
type Evaluator struct {
	UserThreshold  int
	CountThreshold int
}

// NewEvaluator builds an Evaluator from the threshold values in cfg.
func NewEvaluator(cfg *Config) *Evaluator {
	return &Evaluator{
		UserThreshold:  cfg.UserThreshold,
		CountThreshold: cfg.CountThreshold,
	}
}

// ShouldAlert returns true if either crashUser or crashCount has reached the
// configured threshold for that dimension.
func (e *Evaluator) ShouldAlert(d CrashData) bool {
	return d.CrashUser >= e.UserThreshold || d.CrashCount >= e.CountThreshold
}
