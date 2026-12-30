package usecases

import (
	"core/constants"
	domainuser "core/domain/user"
	"maps"
	"strconv"
	"strings"
)

// Check-ins require a point explicitly selected by the author. The mobile
// and web composers have sent both short and nested form names over time.
func checkInFields(values map[string][]string) (map[string][]string, error) {
	for _, key := range []string{"parentPostId", "event[title]"} {
		for _, value := range values[key] {
			if strings.TrimSpace(value) != "" {
				return nil, constants.ErrInvalidInput
			}
		}
	}
	coordinate := func(keys ...string) (float64, bool) {
		var point float64
		found := false
		for _, key := range keys {
			for _, raw := range values[key] {
				number, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
				if err != nil || (found && point != number) {
					return 0, false
				}
				point, found = number, true
			}
		}
		return point, found
	}
	lat, latOK := coordinate("location[lat]", "latitude", "lat")
	lng, lngOK := coordinate("location[lng]", "longitude", "lng")
	if !latOK || !lngOK {
		return nil, constants.ErrPostLocationCoordinates
	}
	if _, err := domainuser.NewCoordinates(lat, lng); err != nil {
		return nil, constants.ErrInvalidInput
	}
	result := maps.Clone(values)
	result["location[lat]"] = []string{strconv.FormatFloat(lat, 'f', -1, 64)}
	result["location[lng]"] = []string{strconv.FormatFloat(lng, 'f', -1, 64)}
	return result, nil
}
