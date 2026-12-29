package project

import "time"

type ActivityEntry struct {
	Value  string    `json:"value"`
	At     time.Time `json:"at"`
	Status string    `json:"status,omitempty"`
}

type Activity struct {
	RepositoryDefault string         `json:"-"`
	Code              *ActivityEntry `json:"code,omitempty"`
	Integration       *ActivityEntry `json:"integration,omitempty"`
	Deployment        *ActivityEntry `json:"deployment,omitempty"`
}
