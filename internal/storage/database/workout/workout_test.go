package workout_test

import (
	"testing"

	"chatbot-go/internal/storage/database/workout"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// [F1203-05] Details 為空時序列化不得帶 details 鍵（舊文件形狀不變）；有值時是陣列.
func TestWorkoutDetailsOmittedWhenEmpty(t *testing.T) {
	tests := []struct {
		name      string
		w         workout.Workout
		wantKey   bool
		wantArray bool
	}{
		{name: "nil details", w: workout.Workout{UserID: "u", Activity: "跑步"}},
		{name: "empty non-nil details", w: workout.Workout{UserID: "u", Activity: "跑步", Details: []workout.Exercise{}}},
		{
			name:      "one exercise",
			w:         workout.Workout{UserID: "u", Activity: "重訓", Details: []workout.Exercise{{Name: "深蹲", Sets: 3, Reps: 10}}},
			wantKey:   true,
			wantArray: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := bson.Marshal(tt.w)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			val, err := bson.Raw(data).LookupErr("details")
			if !tt.wantKey {
				if err == nil {
					t.Fatalf("serialized workout must not contain a details key, got %v", val)
				}
				return
			}
			if err != nil {
				t.Fatalf("details key missing: %v", err)
			}
			if _, ok := val.ArrayOK(); !ok {
				t.Fatalf("details is not an array: %v", val.Type)
			}
		})
	}
}
