package types

import "time"

// AuthUser is the allowlisted account projection returned after register,
// login and authenticated user-info checks. It deliberately reuses the safe
// profile fields and adds owner-only details for account editing. Token
// claims, database UUIDs, credentials, wallet state, preference bitsets,
// realtime metadata, subscriptions and storage paths are never represented.
// SelectedPreferenceBits contains only this authenticated owner's selected
// catalog indexes, including an explicit empty array when nothing is selected.
type AuthUser struct {
	PublicUserProfile
	HideOnlineStatus       bool       `json:"hide_online_status"`
	HideNearby             bool       `json:"hide_nearby"`
	MuteChatNotifications  bool       `json:"mute_chat_notifications"`
	MutePushNotifications  bool       `json:"mute_push_notifications"`
	DateOfBirth            *time.Time `json:"date_of_birth,omitempty"`
	UserRole               string     `json:"user_role,omitempty"`
	SelectedPreferenceBits []int      `json:"selected_preference_bits"`
}
