package domain

type WorktreeVolumeSubmission struct {
	Submission          Submission `json:"submission"`
	AssignmentID        ID         `json:"assignment_id"`
	AuthorityGeneration int64      `json:"authority_generation"`
	TurnID              ID         `json:"turn_id"`
	VolumeGeneration    string     `json:"volume_generation"`
}
