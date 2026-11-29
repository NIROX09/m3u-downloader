package mediathek

import "encoding/json"

func MapEntry(entry SearchEntry, raw json.RawMessage) Item {
	return Item{
		ExternalKey: entry.ID,
		ContentType: ContentTypeUnknown,
		Channel:     entry.Channel,
		Topic:       entry.Topic,
		Title:       entry.Title,
		Description: entry.Description,
		Timestamp:   entry.Timestamp,
		Duration:    entry.Duration,
		Size:        entry.Size,
		WebsiteURL:  entry.WebsiteURL,
		SubtitleURL: entry.SubtitleURL,
		VideoURL:    entry.VideoURL,
		VideoLowURL: entry.VideoLowURL,
		VideoHDURL:  entry.VideoHDURL,
		RawMetadata: append(json.RawMessage(nil), raw...),
	}
}

func (item Item) PreferredVideoURL() string {
	for _, candidate := range []string{item.VideoHDURL, item.VideoURL, item.VideoLowURL} {
		if candidate != "" {
			return candidate
		}
	}
	return ""
}
