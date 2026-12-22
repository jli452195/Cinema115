package model

type UserPlaybackLease struct {
	ActorServerID  string `json:"actorServerId,omitempty"`
	ActorEmbyID    string `json:"actorEmbyId,omitempty"`
	BindingVersion int64  `json:"bindingVersion,omitempty"`
	AuthSession    string `json:"authSession,omitempty"`
	FirstIssuedAt  int64  `json:"firstIssuedAt,omitempty"`
	CandidateUntil int64  `json:"candidateUntil,omitempty"`
	Device         string `json:"device,omitempty"`
	PlaybackSource string `json:"playbackSource,omitempty"`
	LastPlaybackAt int64  `json:"lastPlaybackAt,omitempty"`
	IssuedAt       int64  `json:"issuedAt,omitempty"`
	HandoffAt      int64  `json:"handoffAt,omitempty"`
	EventFallback  string `json:"eventFallback,omitempty"`
	Key            string `json:"key"`
	UserID         string `json:"userId"`
	ServerID       string `json:"serverId"`
	SessionDigest  string `json:"sessionDigest"`
	EventKey       string `json:"eventKey"`
	ObservationKey string `json:"observationKey"`
	Item           string `json:"item"`
	Generation     uint64 `json:"generation"`
	Issued         bool   `json:"issued"`
	UpdatedAt      int64  `json:"updatedAt"`
	ExpiresAt      int64  `json:"expiresAt"`

	Target UserPlaybackTarget `json:"target"`

	// Display-only observations; never used for capacity, authorization or handoff.
	PlaybackState   string `json:"playbackState,omitempty"`
	PlaybackStateAt int64  `json:"playbackStateAt,omitempty"`
}

// Snapshot of the credential configuration used by the last successful link
// issuance. It never contains credentials, a CDN URL, or a donor account.
type UserPlaybackTarget struct {
	AccountID   string `json:"accountId,omitempty"`
	AccountName string `json:"accountName,omitempty"`
	Source      string `json:"source,omitempty"`
	IssuedAt    int64  `json:"issuedAt,omitempty"`
}

type UserPlaybackDocument struct {
	DevicePolicy   PlaybackDevicePolicy         `json:"devicePolicy"`
	PolicyRevision uint64                       `json:"policyRevision"`
	Leases         map[string]UserPlaybackLease `json:"leases"`
	Stopped        map[string]int64             `json:"stopped"`
	Generation     uint64                       `json:"generation"`
}

// Modes are extensible strategies, not a boolean playback permission.
type PlaybackDevicePolicy struct {
	Mode           string `json:"mode"`
	SilenceSeconds int    `json:"silenceSeconds"`
}
