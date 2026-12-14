package webhook

import (
	"chatbot-go/internal/conversation"
	"chatbot-go/internal/intent"
	"chatbot-go/internal/storage/database/profile"
	"runtime"
	"strings"
	"testing"
)

// fu34 件3 + 件4 的單元測試（預期值來自規格、裁決與 GTD 單，不來自碼的觀測）.

// TestPurchaseWorkoutVeto [F1208-21][F1208-22][F1208-29] 購買句否決、組數例外、去掉購買詞再判記餐.
func TestPurchaseWorkoutVeto(t *testing.T) {
	const (
		kQA       = "qa"       // 0 運動、0 餐、無待答、問答 1 次
		kMeal     = "meal"     // AI 停用：記一餐、0 運動、無待答、問答 0 次
		kRecorded = "recorded" // 運動 1 筆、問答 0 次
		kAsk      = "ask"      // 0 運動、待答 strength_sets、問答 0 次
	)
	cases := []struct {
		name, text string
		aiOff      bool
		want       string
	}{
		{"on_bought_dumbbell_reps", "我買了20公斤啞鈴 10下", false, kQA},
		// 已知殘餘：「一組」（一套啞鈴）被當組數，不否決、記一筆；與 known_residual_bought_one_set_of_dumbbells 同型，改規則時兩列一起改.
		{"known_residual_bought_one_set_of_dumbbells_buy_le", "我買了一組 20公斤啞鈴", false, kRecorded},
		{"on_bought_plates", "買到 槓片 20公斤", false, kQA},
		{"on_new_bar_with_bench_press", "入手新槓 臥推 60公斤 5組", false, kRecorded},
		{"on_bought_then_did_sets", "我買了啞鈴 然後做了 3組10下", false, kRecorded},
		// 去掉購買詞後與「啞鈴 做了10下彎舉」同結果：重訓 AI 失敗、規則沒有組數可記 → 落問答（購買詞不是原因）.
		{"on_just_bought_did_curls_no_sets_same_as_without_purchase_word", "剛買了啞鈴 做了10下彎舉", false, kQA},
		{"on_just_bought_did_curls_with_sets", "剛買了啞鈴 做了 3組10下彎舉", false, kRecorded},
		{"on_bought_a_lunchbox", "我買了一個便當", false, kQA},
		{"on_bought_chicken_leg_lunchbox", "午餐買了雞腿便當", false, kQA},
		{"on_bought_treadmill_did_cardio", "我買了跑步機 跑了30分鐘", false, kRecorded},
		{"on_empty_bar_no_purchase_word", "槓鈴 20公斤 空槓 10下", false, kAsk},
		{"on_got_dumbbell_reps", "我買到20公斤啞鈴 10下", false, kQA},
		{"on_picked_up_dumbbell_reps", "入手20公斤啞鈴 10下", false, kQA},
		{"on_picked_up_past_tense_reps", "我入手了20公斤啞鈴 10下", false, kQA},
		{"on_got_then_did_sets_arabic", "我買到啞鈴 然後做了 3組10下", false, kRecorded},
		{"on_got_then_did_sets_chinese_numeral", "我買到啞鈴 然後做了 三組十下", false, kRecorded},
		{"on_got_then_did_two_sets", "我買到啞鈴 做了 兩組", false, kRecorded},
		{"on_got_two_sets_of_sofa", "我買到兩組沙發", false, kQA},
		// 已知殘餘：「一組」被讀成組數；85d8d16 現況相同，改規則時改這列.
		{"known_residual_bought_one_set_of_dumbbells", "我買到一組 20公斤啞鈴", false, kRecorded},
		{"on_just_got_did_curls", "剛買到啞鈴 做了10下彎舉", false, kQA},
		{"off_bought_dumbbell_reps_legacy_meal", "我買了20公斤啞鈴 10下", true, kMeal},
		{"off_got_dumbbell_reps_legacy_asks", "我買到20公斤啞鈴 10下", true, kAsk},
		{"off_empty_bar", "槓鈴 20公斤 空槓 10下", true, kAsk},
		{"off_new_bar_with_bench_press", "入手新槓 臥推 60公斤 5組", true, kRecorded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var f *legacyGoldenFixture
			if tc.aiOff {
				f = aiT3cParseFixture(t, "")
			} else {
				f, _ = aiT3cFixture(t, aiT3cDecisionRef(intent.LogWorkout, intent.ConfidenceHigh, nil))
			}
			f.send(t, tc.text)
			st := aiT3eState(t, f.h)
			ask := st != nil && st.Type == conversation.TypeStrengthSets
			w, m, q := len(f.workouts.Items), len(f.meals.Items), f.qa.count()
			var ok bool
			switch tc.want {
			case kQA:
				ok = w == 0 && m == 0 && st == nil && q == 1
			case kMeal:
				ok = w == 0 && m == 1 && st == nil && q == 0
			case kRecorded:
				ok = w == 1 && m == 0 && st == nil && q == 0
			case kAsk:
				ok = w == 0 && m == 0 && ask && q == 0
			}
			if !ok {
				t.Errorf("want %s; got workouts=%d meals=%d ask=%v hasState=%v qa=%d", tc.want, w, m, ask, st != nil, q)
			}
		})
	}
}

// TestPurchaseWordMealStillMeal [F1208-29] 防誤放：分類器判 log_meal 的購買句照記餐（去購買詞只動 log_workout 的記餐否決）.
func TestPurchaseWordMealStillMeal(t *testing.T) {
	f, _ := aiT3cFixture(t, aiT3cDecisionRef(intent.LogMeal, intent.ConfidenceHigh, nil))
	f.send(t, "我買了一個便當")
	if len(f.meals.Items) != 1 || len(f.workouts.Items) != 0 || f.qa.count() != 0 {
		t.Errorf("meals=%d workouts=%d qa=%d, want 1/0/0", len(f.meals.Items), len(f.workouts.Items), f.qa.count())
	}
}

// [F1208-61] thirdPersonNear / selfSpeaking / vetoedByWord 註解所寫的子句與豁免規則,由本表各列守(註解本身沒有機械判準).
// TestThirdPersonProfileVeto [F1208-23][F1208-24] 他人身體資料逐欄否決（AI 開）與退路不動（AI 停用）.
func TestThirdPersonProfileVeto(t *testing.T) {
	// [F1214-12] 決策 1ea7564e：欄位全被否決（want 全零）的列問答 0 次、回固定句 F1214-01（原 qa=1 轉問答）；[F1214-07] row41 兩列右側否決也全清.
	cases := []struct {
		name, text string
		args       map[string]string
		want       profile.Profile
		qa         int
	}{
		{"friend_weight", "朋友體重80公斤", map[string]string{"weight_kg": "80"}, profile.Profile{}, 0},
		{"mom_height", "媽媽身高160", map[string]string{"height_cm": "160"}, profile.Profile{}, 0},
		{"bf_age", "我男友 30歲", map[string]string{"age": "30"}, profile.Profile{}, 0},
		{"bf_age_and_my_weight", "我男友30歲 我體重60", map[string]string{"age": "30", "weight_kg": "60"}, profile.Profile{WeightKG: 60}, 0},
		{"bf_age_and_my_weight_args_weight_only", "我男友30歲 我體重60", map[string]string{"weight_kg": "60"}, profile.Profile{WeightKG: 60}, 0},
		{"row41_weight_only", "體重 70 我男友 30歲", map[string]string{"weight_kg": "70"}, profile.Profile{}, 0},
		{"row41_age_in_args", "體重 70 我男友 30歲", map[string]string{"weight_kg": "70", "age": "30"}, profile.Profile{}, 0},
		{"my_weight_then_friend_number_self", "我體重80公斤 朋友75", map[string]string{"weight_kg": "80"}, profile.Profile{WeightKG: 80}, 0},
		{"my_weight_then_friend_number_friend", "我體重80公斤 朋友75", map[string]string{"weight_kg": "75"}, profile.Profile{}, 0},
		{"husband_height_then_my_height_self", "老公身高175 我160", map[string]string{"height_cm": "160"}, profile.Profile{HeightCM: 160}, 0},
		{"husband_height_then_my_height_husband", "老公身高175 我160", map[string]string{"height_cm": "175"}, profile.Profile{}, 0},
		{"friend_said_my_weight", "我朋友說我體重 70", map[string]string{"weight_kg": "70"}, profile.Profile{WeightKG: 70}, 0},
		{"friend_said_my_weight_then_his", "朋友說我體重70,他體重80", map[string]string{"weight_kg": "70"}, profile.Profile{WeightKG: 70}, 0},
		{"self_weight", "我體重80公斤", map[string]string{"weight_kg": "80"}, profile.Profile{WeightKG: 80}, 0},
		{"self_age", "我30歲", map[string]string{"age": "30"}, profile.Profile{Age: 30}, 0},
		{"self_age_then_girlfriend_age", "我30歲 男朋友28歲", map[string]string{"age": "30"}, profile.Profile{Age: 30}, 0},
		{"coworker_weight", "同事體重90", map[string]string{"weight_kg": "90"}, profile.Profile{}, 0},
		// [F1208-31] 短稱謂與「姊姊」.
		{"mom_short_weight", "我媽體重80公斤", map[string]string{"weight_kg": "80"}, profile.Profile{}, 0},
		{"dad_short_height", "我爸身高175", map[string]string{"height_cm": "175"}, profile.Profile{}, 0},
		{"bro_short_age", "我哥 30歲", map[string]string{"age": "30"}, profile.Profile{}, 0},
		{"sis_double_weight", "姊姊體重50公斤", map[string]string{"weight_kg": "50"}, profile.Profile{}, 0},
		{"old_mom_age", "我老媽 60歲", map[string]string{"age": "60"}, profile.Profile{}, 0},
		{"grandma_weight", "阿嬤體重45公斤", map[string]string{"weight_kg": "45"}, profile.Profile{}, 0},
		{"mom_short_sex", "我媽性別女", map[string]string{"sex": "female"}, profile.Profile{}, 0},
		{"mom_said_my_weight", "我媽說我體重 70", map[string]string{"weight_kg": "70"}, profile.Profile{WeightKG: 70}, 0},
		{"dad_thinks_my_weight", "我爸覺得我太胖 體重90", map[string]string{"weight_kg": "90"}, profile.Profile{WeightKG: 90}, 0},
		// [F1208-32] 視窗到子句邊界、「比我」不豁免、往前多看一個子句.
		{"friend_long_clause_weight", "我朋友昨天去健身房量體重是80公斤", map[string]string{"weight_kg": "80"}, profile.Profile{}, 0},
		{"friend_prev_clause_weight", "我朋友，體重80公斤", map[string]string{"weight_kg": "80"}, profile.Profile{}, 0},
		{"friend_told_me_her_weight", "朋友跟我說她體重80", map[string]string{"weight_kg": "80"}, profile.Profile{}, 0},
		{"friend_heavier_than_me", "朋友比我重 80公斤", map[string]string{"weight_kg": "80"}, profile.Profile{}, 0},
		{"friend_number_then_my_weight", "朋友75，我體重80", map[string]string{"weight_kg": "80"}, profile.Profile{WeightKG: 80}, 0},
		// [F1208-33] 代名詞「他」「她」；「其他」「吉他」不算.
		{"he_pronoun_vetoed", "他 80 公斤", map[string]string{"weight_kg": "80"}, profile.Profile{}, 0},
		{"she_weight", "她體重50", map[string]string{"weight_kg": "50"}, profile.Profile{}, 0},
		{"he_said_my_weight", "他說我體重 70", map[string]string{"weight_kg": "70"}, profile.Profile{WeightKG: 70}, 0},
		{"qita_weight", "其他不變 體重70", map[string]string{"weight_kg": "70"}, profile.Profile{WeightKG: 70}, 0},
		{"guitar_weight", "吉他課後 體重70", map[string]string{"weight_kg": "70"}, profile.Profile{WeightKG: 70}, 0},
		// 夾具繞過 validSex：本列只守「其他」不算第三人詞；產品對這句不寫性別由 TestSexNegationNotWritten 守（決策 9d19e813）
		{"qita_my_sex", "其他資料 我性別女", map[string]string{"sex": "female"}, profile.Profile{Sex: profile.SexFemale}, 0},
		// [F1208-34] 數字整段比對，不落在更長的數字裡.
		{"friend_height_my_weight_substring", "朋友身高165，我65公斤", map[string]string{"weight_kg": "65"}, profile.Profile{WeightKG: 65}, 0},
		{"friend_height_full_number", "朋友身高165，我65公斤", map[string]string{"height_cm": "165"}, profile.Profile{}, 0},
		{"friend_weight_trailing_dot", "朋友體重80.", map[string]string{"weight_kg": "80"}, profile.Profile{}, 0},
		// [F1208-62] 小數同樣整段比對：第三人詞＋小數照樣否決，自述的小數照寫.
		{"friend_weight_decimal", "朋友體重65.5", map[string]string{"weight_kg": "65.5"}, profile.Profile{}, 0},
		{"self_weight_decimal", "我體重65.5", map[string]string{"weight_kg": "65.5"}, profile.Profile{WeightKG: 65.5}, 0},
		// [F1208-64] 數字記號切法與 intent 的 numberInText 一致：「65.5.3」切成 65.5 與 3，65.5 貼著第三人詞照樣否決.
		{"friend_weight_dotted_tail", "朋友體重65.5.3", map[string]string{"weight_kg": "65.5"}, profile.Profile{}, 0},
		// [F1208-102] 尾段「3」是獨立數字記號，貼著第三人詞同樣否決；夾具繞過 Validate（正式路徑 3 公斤會被 ValidateProfile 擋），本列只守否決端.
		{"friend_weight_dotted_tail_three", "朋友體重65.5.3", map[string]string{"weight_kg": "3"}, profile.Profile{}, 0},
		// [F1208-65] 身高小數同樣逐欄否決.
		{"friend_height_decimal", "朋友身高158.5", map[string]string{"height_cm": "158.5"}, profile.Profile{}, 0},
		// [F1208-36] 清單寫法逐子句往前帶.
		{"enum_mom_age_third_clause", "我媽身高160，體重55，60歲", map[string]string{"age": "60"}, profile.Profile{}, 0},
		{"enum_mom_all_three", "我媽身高160，體重55，60歲", map[string]string{"height_cm": "160", "weight_kg": "55", "age": "60"}, profile.Profile{}, 0},
		{"enum_friend_weight_third_clause", "我朋友阿明，身高180，體重80", map[string]string{"weight_kg": "80"}, profile.Profile{}, 0},
		{"two_clauses_back", "我朋友，昨天去量，體重80公斤", map[string]string{"weight_kg": "80"}, profile.Profile{}, 0},
		{"enum_dad_newline_list", "我爸\n身高170\n體重80", map[string]string{"weight_kg": "80"}, profile.Profile{}, 0},
		{"break_space_break", "我朋友， ，體重80", map[string]string{"weight_kg": "80"}, profile.Profile{}, 0},
		{"break_tilde_break", "我朋友，～，體重80", map[string]string{"weight_kg": "80"}, profile.Profile{}, 0},
		// [F1208-37] 只有「我」是自述；「自己」與「沒我/不像我/比起我」不是.
		{"reflexive_ziji", "我媽自己量體重55公斤", map[string]string{"weight_kg": "55"}, profile.Profile{}, 0},
		{"reflexive_ziji_prev_clause", "我爸自己量的，體重80", map[string]string{"weight_kg": "80"}, profile.Profile{}, 0},
		{"compare_mei_wo", "朋友沒我重，才60公斤", map[string]string{"weight_kg": "60"}, profile.Profile{}, 0},
		{"compare_bu_xiang_wo", "朋友不像我，體重80", map[string]string{"weight_kg": "80"}, profile.Profile{}, 0},
		{"compare_biqi_wo", "朋友比起我，體重80", map[string]string{"weight_kg": "80"}, profile.Profile{}, 0},
		// [F1208-56] 「自己」不算自述：自己所在子句不停止往前帶，仍否決.
		{"reflexive_ziji_own_clause", "我爸，自己量，體重80", map[string]string{"weight_kg": "80"}, profile.Profile{}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := aiT3cFixture(t, aiT3cDecisionRef(intent.UpdateProfile, intent.ConfidenceHigh, tc.args))
			f.send(t, tc.text)
			got := aiT3cProfile(f)
			if got.WeightKG != tc.want.WeightKG || got.HeightCM != tc.want.HeightCM || got.Age != tc.want.Age || got.Sex != tc.want.Sex || f.qa.count() != tc.qa {
				t.Errorf("profile=%+v qa=%d, want %+v qa=%d", got, f.qa.count(), tc.want, tc.qa)
			}
			if tc.want.WeightKG == 0 && tc.want.HeightCM == 0 && tc.want.Age == 0 && tc.want.Sex == "" {
				if reply, _ := lastMessage(t, f.api)["text"].(string); reply != g1NotYoursReply {
					t.Errorf("[F1214-12] reply = %q, want %q", reply, g1NotYoursReply)
				}
			}
		})
	}
	// AI 停用：[F1208-91] 決策 463a596b、dc4326fb E/G（GTD:d65e7a92）：原「退路不動（決策 77fb2a5e e1）」作廢，退路也套第三人否決，不寫、落問答.
	off := []struct {
		name, text string
		want       profile.Profile
		qa         int
	}{
		{"off_friend_weight_vetoed", "朋友體重80公斤", profile.Profile{}, 1},
		{"off_coworker_weight_vetoed", "同事體重90", profile.Profile{}, 1},
		{"off_he_80kg_goes_to_qa", "他 80 公斤", profile.Profile{}, 1},
	}
	for _, tc := range off {
		t.Run(tc.name, func(t *testing.T) {
			f := aiT3cParseFixture(t, "")
			f.send(t, tc.text)
			got := aiT3cProfile(f)
			if got.WeightKG != tc.want.WeightKG || got.HeightCM != tc.want.HeightCM || got.Age != tc.want.Age || f.qa.count() != tc.qa {
				t.Errorf("profile=%+v qa=%d, want %+v qa=%d", got, f.qa.count(), tc.want, tc.qa)
			}
		})
	}
}

// TestThirdPersonBeforeLinearAlloc [F1208-55] 極端輸入下配置量隨輸入線性（平方版 10 次約 750 KB，線性版約 20 KB）.
// 不可 t.Parallel：TotalAlloc 是行程全域計數.
func TestThirdPersonBeforeLinearAlloc(t *testing.T) {
	prefix := "我" + strings.Repeat("30，", 165)
	if thirdPersonBefore(prefix) {
		t.Fatal("warm-up: first clause has 我, want false")
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for i := 0; i < 10; i++ {
		thirdPersonBefore(prefix)
	}
	runtime.ReadMemStats(&after)
	if got := after.TotalAlloc - before.TotalAlloc; got >= 128<<10 {
		t.Errorf("TotalAlloc delta = %d bytes over 10 calls, want < %d", got, 128<<10)
	}
}

// TestThirdPersonProfileClarifyPath [F1208-25] 反問卡按鈕路徑經同一個 route 否決.
func TestThirdPersonProfileClarifyPath(t *testing.T) {
	cases := []struct {
		name, text string
		args       map[string]string
		wantWrite  bool
	}{
		{"friend_weight_declined", "朋友體重80公斤", map[string]string{"weight_kg": "80"}, false},
		{"bf_age_declined", "我男友 30歲", map[string]string{"age": "30"}, false},
		{"self_weight_written", "我體重80公斤", map[string]string{"weight_kg": "80"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newAiT3eFix(t, aiT3eHigh(intent.Chitchat))
			aiT3eSetCard(t, f.h, tc.text, tc.args, intent.UpdateProfile, intent.Chitchat)
			f.tapButton("更新身體資料")
			if tc.wantWrite {
				if len(f.profiles.Items) != 1 || len(f.qa.asked) != 0 {
					t.Errorf("profiles=%d qa=%d, want 1/0", len(f.profiles.Items), len(f.qa.asked))
				}
				return
			}
			aiT3eWantNoWrites(t, f)
			// [F1214-12] 決策 1ea7564e：全被否決回固定句、不轉問答（原預期 qa asked = 1）.
			if len(f.qa.asked) != 0 {
				t.Errorf("qa asked = %d, want 0", len(f.qa.asked))
			}
			if reply, _ := lastMessage(t, f.api)["text"].(string); reply != g1NotYoursReply {
				t.Errorf("reply = %q, want %q", reply, g1NotYoursReply)
			}
		})
	}
}
