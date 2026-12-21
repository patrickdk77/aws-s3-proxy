package metrics

import (
	"errors"
	"fmt"
	"maps"
	"testing"

	"github.com/aws/smithy-go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
)

func reads(t *testing.T, action, code, source string) float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"action": action,
		"responseCode": code, "source": source}
	for _, f := range families {
		if f.GetName() != "s3_http_requests_total" {
			continue
		}
		for _, m := range f.GetMetric() {
			got := map[string]string{}
			for _, l := range m.GetLabel() {
				got[l.GetName()] = l.GetValue()
			}
			if maps.Equal(got, want) {
				return m.GetCounter().GetValue()
			}
		}
	}
	return 0
}

type labels struct{ action, code, source string }

func counts(t *testing.T, ls ...labels) []float64 {
	t.Helper()
	out := make([]float64, len(ls))
	for i, l := range ls {
		out[i] = reads(t, l.action, l.code, l.source)
	}
	return out
}

func TestUpdateS3ReadsLabels(t *testing.T) {
	ok := labels{GetObjectAction, DefaultResponseCode, ProxySource}
	nsk := labels{GetObjectAction, "NoSuchKey", ProxySource}
	unk := labels{ListObjectAction, UnknownS3Error, HealthcheckSource}
	all := []labels{ok, nsk, unk}
	apiErr := &smithy.GenericAPIError{Code: "NoSuchKey"}
	for _, c := range []struct {
		err    error
		action string
		source string
		bumped int
	}{
		{nil, GetObjectAction, ProxySource, 0},
		{apiErr, GetObjectAction, ProxySource, 1},
		{fmt.Errorf("get: %w", apiErr), GetObjectAction,
			ProxySource, 1},
		{errors.New("dial tcp: refused"), ListObjectAction,
			HealthcheckSource, 2},
	} {
		before := counts(t, all...)
		UpdateS3Reads(c.err, c.action, c.source)
		after := counts(t, all...)
		for i := range all {
			want := before[i]
			if i == c.bumped {
				want++
			}
			assert.Equal(t, want, after[i], "%v %v", c.err, all[i])
		}
	}
}

func TestUpdateS3ReadsNotModifiedIsOK(t *testing.T) {
	ok := labels{GetObjectAction, DefaultResponseCode, ProxySource}
	nm := labels{GetObjectAction, "NotModified", ProxySource}
	before := counts(t, ok, nm)
	UpdateS3Reads(fmt.Errorf("get: %w",
		&smithy.GenericAPIError{Code: "NotModified"}),
		GetObjectAction, ProxySource)
	assert.Equal(t, []float64{before[0] + 1, before[1]},
		counts(t, ok, nm))
}
