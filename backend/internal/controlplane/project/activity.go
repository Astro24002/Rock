package project

import "time"

type ActivityEntry struct {
	Value string    `json:"value"`
	At    time.Time `json:"at"`
}

type Activity struct {
	Code        *ActivityEntry `json:"code,omitempty"`
	Integration *ActivityEntry `json:"integration,omitempty"`
	Deployment  *ActivityEntry `json:"deployment,omitempty"`
}
