package fitness

// SetCount [F1203-02] 規則退路數出的組數與秒數（不認動作名）.
type SetCount struct {
	Sets    int
	Seconds float64
}

// CountSetsRule [F1203-02] 規則退路：數文字裡的「N組」「N秒」；契約批 stub，數不出來回 ok=false.
func CountSetsRule(text string) (SetCount, bool) { return SetCount{}, false }
