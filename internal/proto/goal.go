package proto

import "github.com/charmbracelet/crush/internal/goal"

type GoalRequest struct {
	Action    string `json:"action"`
	GoalID    string `json:"goal_id,omitempty"`
	Objective string `json:"objective,omitempty"`
	Resume    bool   `json:"resume,omitempty"`
}

type GoalResponse struct {
	Goal *goal.Goal `json:"goal"`
}
