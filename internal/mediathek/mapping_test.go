package mediathek

import "testing"

func TestPreferredHTTPVideoURLAlwaysPrefersHighestAvailableQuality(t *testing.T) {
	tests := []struct {
		name     string
		hd       string
		standard string
		low      string
		want     string
		wantErr  bool
	}{
		{
			name:     "HD takes priority",
			hd:       "https://example.test/hd.mp4",
			standard: "https://example.test/standard.mp4",
			low:      "https://example.test/low.mp4",
			want:     "https://example.test/hd.mp4",
		},
		{
			name:     "standard is next best",
			standard: "https://example.test/standard.mp4",
			low:      "https://example.test/low.mp4",
			want:     "https://example.test/standard.mp4",
		},
		{
			name: "low quality is last resort",
			low:  "https://example.test/low.mp4",
			want: "https://example.test/low.mp4",
		},
		{
			name:     "invalid HD falls back to valid standard",
			hd:       "file:///local/video.mp4",
			standard: "https://example.test/standard.mp4",
			want:     "https://example.test/standard.mp4",
		},
		{
			name:     "no supported URLs",
			hd:       "not a URL",
			standard: "file:///local/video.mp4",
			wantErr:  true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := PreferredHTTPVideoURL(test.hd, test.standard, test.low)
			if (err != nil) != test.wantErr {
				t.Fatalf("PreferredHTTPVideoURL() error = %v, wantErr %v", err, test.wantErr)
			}
			if got != test.want {
				t.Fatalf("PreferredHTTPVideoURL() = %q, want %q", got, test.want)
			}
		})
	}
}
