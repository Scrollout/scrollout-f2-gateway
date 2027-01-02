package database

import (
	"fmt"
	"testing"

	"github.com/Scrollout/scrollout-f2-shared/expect"
)

func TestTheLimitOfEachType(t *testing.T) {
	t.Parallel()
	zero, one := int64(0), int64(1)
	for _, test := range []struct {
		value any
		want  bool
	}{
		{nil, true},
		{false, true},
		{true, true},
		{"", false},
		{"a", true},
		{[]byte{}, false},
		{[]byte("a"), true},
		{int32(0), false},
		{int32(1), true},
		{int64(0), false},
		{int64(1), true},
		{(*int64)(nil), true},
		{&zero, false},
		{&one, true},
		{[]int64{}, true},
		{[]int64{1}, true},
		{[]int64{1, 0}, false},
		{1.5, false},
	} {
		expect.Equal(t, fmt.Sprintf("%T %v is permitted", test.value, test.value), isValid(test.value), test.want)
	}
}
