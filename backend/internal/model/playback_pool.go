package model

// Pool records never contain credentials, tokens or CDN URLs.
type PlaybackPoolSettings struct {
	ED2KRelayMode     string `json:"ed2kRelayMode,omitempty"`
	NotificationBotID string `json:"notificationBotId"`
	MaxSessions       int    `json:"maxSessions"`
	MaxAttempts       int    `json:"maxAttempts"`
	BudgetSeconds     int    `json:"budgetSeconds"`
	LeaseMinutes      int    `json:"leaseMinutes"`
	CooldownSeconds   int    `json:"cooldownSeconds"`
	UIDIntervalMS     int    `json:"uidIntervalMs"`
	GlobalIntervalMS  int    `json:"globalIntervalMs"`
}

type PlaybackPoolLease struct {
	ActorEmbyID        string `json:"actorEmbyId,omitempty"`
	BindingVersion     int64  `json:"bindingVersion,omitempty"`
	ServerID           string `json:"serverId,omitempty"`
	UserTarget         bool   `json:"userTarget,omitempty"`
	SlotKey            string `json:"slotKey,omitempty"`
	BorrowedKey        string `json:"borrowedKey,omitempty"`
	BorrowedGeneration uint64 `json:"borrowedGeneration,omitempty"`
	EventFallback      string `json:"eventFallback,omitempty"`
	UserGeneration     uint64 `json:"userGeneration,omitempty"`
	ObservationKey     string `json:"observationKey,omitempty"`
	Key                string `json:"key"`
	SessionKey         string `json:"sessionKey,omitempty"`
	Stopped            bool   `json:"stopped,omitempty"`
	UserID             string `json:"userId"`
	AccountID          string `json:"accountId"`
	UID                string `json:"uid"`
	Revision           uint64 `json:"revision"`
	DirectoryID        string `json:"directoryId"`
	Generation         uint64 `json:"generation"`
	Issued             bool   `json:"issued"`
	IssuedAt           int64  `json:"issuedAt,omitempty"`
	ExpiresAt          int64  `json:"expiresAt"`
}

type PlaybackPoolHealth struct {
	FailureSince int64  `json:"failureSince,omitempty"`
	AlertBotID   string `json:"alertBotId,omitempty"`
	AlertEventID uint64 `json:"alertEventId,omitempty"`
	Fault        string `json:"fault,omitempty"`
	Sequence     uint64 `json:"sequence"`
	Failures     int    `json:"failures"`
	NextProbe    int64  `json:"nextProbe"`
	UID          string `json:"uid"`
	Revision     uint64 `json:"revision"`
	State        string `json:"state"`
	Until        int64  `json:"until"`
	CheckedAt    int64  `json:"checkedAt"`
}

// A successful playback fixes the user's target without reserving capacity.
// Generation fences requests prepared before a later successful switch.
type PlaybackPoolAssignment struct {
	StandaloneServerID string `json:"standaloneServerId,omitempty"`
	AccountID          string `json:"accountId"`
	UID                string `json:"uid"`
	Generation         uint64 `json:"generation"`
}

type PlaybackPoolAccount struct {
	ED2KRelayGrant   uint64 `json:"ed2kRelayGrant,omitempty"`
	ED2KRelayEnabled bool   `json:"ed2kRelayEnabled,omitempty"`
	ED2KRelayUID     string `json:"ed2kRelayUid,omitempty"`
	ED2KRelayEpoch   uint64 `json:"ed2kRelayEpoch,omitempty"`
}

type PlaybackPoolDocument struct {
	Accounts      map[string]PlaybackPoolAccount    `json:"accounts,omitempty"`
	Assignments   map[string]PlaybackPoolAssignment `json:"assignments,omitempty"`
	Events        []PlaybackPoolEvent               `json:"events,omitempty"`
	EventSequence uint64                            `json:"eventSequence"`
	GlobalUntil   int64                             `json:"globalUntil,omitempty"`
	Settings      PlaybackPoolSettings              `json:"settings"`
	Leases        map[string]PlaybackPoolLease      `json:"leases"`
	Health        map[string]PlaybackPoolHealth     `json:"health"`
	Modes         map[string]string                 `json:"modes"`
	Generation    uint64                            `json:"generation"`
}

// 健康通知队列用于入队去重、发送前复核和恢复配对，不保存凭据。
type PlaybackPoolEvent struct {
	Since      int64  `json:"since,omitempty"`
	RecoveryOf uint64 `json:"recoveryOf,omitempty"`
	ID         uint64 `json:"id"`
	AccountID  string `json:"accountId"`
	State      string `json:"state"`
	BotID      string `json:"botId,omitempty"`
	Delivered  bool   `json:"delivered,omitempty"`
}
