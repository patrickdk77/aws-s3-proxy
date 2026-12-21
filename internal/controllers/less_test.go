package controllers

import (
	"sort"
	"testing"
	"time"

	"github.com/patrickdk77/aws-s3-proxy/internal/config"
	"github.com/stretchr/testify/assert"
)

func sortSetting(t *testing.T, setting string) {
	t.Helper()
	old := config.Config
	t.Cleanup(func() { config.Config = old })
	t.Setenv("SORT", setting)
	config.Setup()
}

func less(a, b s3item) bool {
	return s3objects{a, b}.Less(0, 1)
}

func named(n string) s3item { return s3item{file: n} }

func TestLessDirectoryBeforeFile(t *testing.T) {
	for _, s := range []string{"fileasc", "filedesc", "dateasc",
		"datedesc", "numberasc", "numberdesc"} {
		sortSetting(t, s)
		assert.True(t, less(named("z/"), named("a")), s)
		assert.False(t, less(named("a"), named("z/")), s)
	}
}

func TestLessByDate(t *testing.T) {
	early := s3item{"b", 1, time.Unix(100, 0)}
	late := s3item{"a", 1, time.Unix(200, 0)}
	sortSetting(t, "datedesc")
	assert.True(t, less(late, early))
	assert.False(t, less(early, late))
	sortSetting(t, "dateasc")
	assert.True(t, less(early, late))
	assert.False(t, less(late, early))
}

func TestSortByDateOrder(t *testing.T) {
	items := func() s3objects {
		return s3objects{
			{"m", 1, time.Unix(200, 0)},
			{"x/", -1, time.Time{}},
			{"a", 1, time.Unix(300, 0)},
			{"z", 1, time.Unix(100, 0)},
		}
	}
	names := func(s s3objects) []string {
		out := make([]string, 0, len(s))
		for _, i := range s {
			out = append(out, i.file)
		}
		return out
	}
	sortSetting(t, "datedesc")
	s := items()
	sort.Sort(s)
	assert.Equal(t, []string{"x/", "a", "m", "z"}, names(s))
	sortSetting(t, "dateasc")
	s = items()
	sort.Sort(s)
	assert.Equal(t, []string{"x/", "z", "m", "a"}, names(s))
}

func TestLessCaseOnlyDifference(t *testing.T) {
	sortSetting(t, "fileasc")
	assert.True(t, less(named("A"), named("a")))
	assert.False(t, less(named("a"), named("A")))
	assert.True(t, less(named("a"), named("B")))
	sortSetting(t, "filedesc")
	assert.True(t, less(named("a"), named("A")))
	assert.False(t, less(named("A"), named("a")))
	assert.True(t, less(named("B"), named("a")))
}

func TestLessPrefixAndEqual(t *testing.T) {
	sortSetting(t, "fileasc")
	assert.True(t, less(named("a"), named("ab")))
	assert.False(t, less(named("ab"), named("a")))
	assert.False(t, less(named("a"), named("a")))
	sortSetting(t, "filedesc")
	assert.True(t, less(named("ab"), named("a")))
	assert.False(t, less(named("a"), named("ab")))
	assert.False(t, less(named("a"), named("a")))
}

func TestSortMixedCase(t *testing.T) {
	got := sortedWith(t, "fileasc", "b", "B", "a", "ab", "A")
	assert.Equal(t, []string{"A", "a", "ab", "B", "b"}, got)
}
