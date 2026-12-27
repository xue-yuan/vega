package controllers

import "testing"

func TestUploadLimitsFollowConfiguration(t *testing.T) {
	t.Setenv("UPLOAD_MAX_BYTES", "")
	if got := uploadMaxBytes(); got != defaultMaxUploadBytes {
		t.Errorf("Expected the 5MB default, got %d", got)
	}
	// The default image limit is above Fiber's 4MB body default, so the body
	// limit has to grow with it or such uploads never reach the handler.
	if got := RequestBodyLimit(); got <= defaultMaxUploadBytes {
		t.Errorf("Body limit %d does not leave room for a %d-byte image", got, defaultMaxUploadBytes)
	}

	t.Setenv("UPLOAD_MAX_BYTES", "1048576")
	if got := uploadMaxBytes(); got != 1048576 {
		t.Errorf("Expected 1048576, got %d", got)
	}
	if got := RequestBodyLimit(); got != fiberDefaultBodyLimit {
		t.Errorf("A small image limit should not lower the body limit below Fiber's default, got %d", got)
	}

	t.Setenv("UPLOAD_MAX_BYTES", "lots")
	if got := uploadMaxBytes(); got != defaultMaxUploadBytes {
		t.Errorf("Expected an invalid value to fall back to the default, got %d", got)
	}
}

func TestFormatMB(t *testing.T) {
	for bytes, want := range map[int64]string{5 * 1024 * 1024: "5MB", 4 * 1024 * 1024: "4MB", 4500000: "4.3MB"} {
		if got := formatMB(bytes); got != want {
			t.Errorf("formatMB(%d) = %q, want %q", bytes, got, want)
		}
	}
}

func TestServiceWideUploadLimits(t *testing.T) {
	const mb = 1024 * 1024
	usage := uploadUsage{totalBytes: 9 * 1024 * mb, lastDay: 499}

	if status, _ := usage.serviceLimit(5*mb, 0, 0); status != 0 {
		t.Errorf("Limits of 0 must not refuse anything, got %d", status)
	}

	if status, _ := usage.serviceLimit(5*mb, 10*1024*mb, 500); status != 0 {
		t.Errorf("Expected an upload under both limits to pass, got %d", status)
	}

	if status, _ := usage.serviceLimit(1024*mb+1, 10*1024*mb, 500); status != 503 {
		t.Errorf("Expected an upload past the storage limit to get 503, got %d", status)
	}

	usage.lastDay = 500
	if status, _ := usage.serviceLimit(1, 10*1024*mb, 500); status != 429 {
		t.Errorf("Expected the 501st upload of the day to get 429, got %d", status)
	}
}

func TestServiceWideLimitSettings(t *testing.T) {
	t.Setenv("UPLOAD_TOTAL_QUOTA_BYTES", "9663676416")
	t.Setenv("UPLOAD_DAILY_LIMIT", "-3")

	if got := uploadTotalQuotaBytes(); got != 9663676416 {
		t.Errorf("Expected 9663676416, got %d", got)
	}
	if got := uploadDailyLimit(); got != 0 {
		t.Errorf("Expected an invalid limit to mean unlimited, got %d", got)
	}
}

func TestCheckUploadLimitsRejectsTypos(t *testing.T) {
	t.Setenv("UPLOAD_DAILY_LIMIT", "500")
	t.Setenv("UPLOAD_TOTAL_QUOTA_BYTES", "9GB")
	if err := CheckUploadLimits(); err == nil {
		t.Error("Expected a malformed limit to be rejected at startup")
	}

	t.Setenv("UPLOAD_TOTAL_QUOTA_BYTES", "0")
	if err := CheckUploadLimits(); err != nil {
		t.Errorf("Expected 0 (no limit) to be accepted, got %v", err)
	}
}
