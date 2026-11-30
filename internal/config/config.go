// Package config loads and validates AudioMoments runtime settings from the environment.
package config

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

// DefaultStationBankPath is the fallback directory where station JSON fixtures live.
const DefaultStationBankPath = "./stations"

// Config encapsulates the runtime settings for AudioMoments.
type Config struct {
	SubsonicURL       string
	SubsonicUser      string
	SubsonicPassword  string
	AudioMuseURL      string
	AudioMuseAPIToken string
	StationBankPath   string
	Timezone          string
	Location          *time.Location
}

func parseHTTPBaseURL(envName, raw string) (*url.URL, string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, "", fmt.Errorf("invalid %s %q: must be a valid http or https URL", envName, raw)
	}
	return parsed, strings.TrimRight(raw, "/"), nil
}

// Load populates configuration from the process environment, validating required fields
// and parsing the target IANA timezone location.
func Load() (*Config, error) {
	rawURL := strings.TrimSpace(os.Getenv("SUBSONIC_URL"))
	if rawURL == "" {
		return nil, fmt.Errorf("SUBSONIC_URL is required")
	}
	_, subsonicURL, err := parseHTTPBaseURL("SUBSONIC_URL", rawURL)
	if err != nil {
		return nil, err
	}

	subsonicUser := strings.TrimSpace(os.Getenv("SUBSONIC_USER"))
	if subsonicUser == "" {
		return nil, fmt.Errorf("SUBSONIC_USER is required")
	}

	subsonicPassword := os.Getenv("SUBSONIC_PASSWORD")
	if subsonicPassword == "" {
		return nil, fmt.Errorf("SUBSONIC_PASSWORD is required")
	}

	rawAudioMuseURL := strings.TrimSpace(os.Getenv("AUDIOMUSE_URL"))
	audioMuseURL := ""
	if rawAudioMuseURL != "" {
		parsedAudioMuseURL, trimmed, err := parseHTTPBaseURL("AUDIOMUSE_URL", rawAudioMuseURL)
		if err != nil {
			return nil, err
		}
		if parsedAudioMuseURL.RawQuery != "" || parsedAudioMuseURL.ForceQuery || parsedAudioMuseURL.Fragment != "" {
			return nil, fmt.Errorf("invalid AUDIOMUSE_URL %q: query strings and fragments are not allowed", rawAudioMuseURL)
		}
		audioMuseURL = trimmed
	}

	audioMuseAPIToken := strings.TrimSpace(os.Getenv("AUDIOMUSE_API_TOKEN"))
	if strings.ContainsAny(audioMuseAPIToken, "\r\n") {
		return nil, fmt.Errorf("invalid AUDIOMUSE_API_TOKEN: must not contain control characters")
	}

	stationBankPath := strings.TrimSpace(os.Getenv("STATION_BANK_PATH"))
	if stationBankPath == "" {
		stationBankPath = DefaultStationBankPath
	}

	tzStr := strings.TrimSpace(os.Getenv("TIMEZONE"))
	var loc *time.Location
	if tzStr != "" {
		parsedLoc, err := time.LoadLocation(tzStr)
		if err != nil {
			return nil, fmt.Errorf("invalid TIMEZONE %q: %w", tzStr, err)
		}
		loc = parsedLoc
	} else {
		loc = time.Local
		tzStr = loc.String()
	}

	return &Config{
		SubsonicURL:       subsonicURL,
		SubsonicUser:      subsonicUser,
		SubsonicPassword:  subsonicPassword,
		AudioMuseURL:      audioMuseURL,
		AudioMuseAPIToken: audioMuseAPIToken,
		StationBankPath:   stationBankPath,
		Timezone:          tzStr,
		Location:          loc,
	}, nil
}
