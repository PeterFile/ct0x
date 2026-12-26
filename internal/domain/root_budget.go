package domain

import "time"

type RootBudgetActivity struct {
	Scope
	DeliveryID      ID
	RootMessageID   ID
	ActorID         ID
	RecipientID     ID
	DiscussionHops  int
	DelegationDepth int
	Directed        bool
}

type RootBudgetUsage struct {
	Turns           int
	FinishedTurns   int
	DirectedWakeups int
	PairWakeups     int
	RunTime         time.Duration
}

type RootBudgetReader interface {
	RootBudgetActivity(Scope, ID) (RootBudgetActivity, error)
	RootBudgetRuntimeNotice(Scope, ID, ID) (bool, error)
	ReservedSummaryDelivery(Scope, ID, ID) (bool, error)
	RootBudgetUsage(Scope, ID, ID, ID, time.Time) (RootBudgetUsage, error)
}

type RootBudgetTransaction interface {
	InsertRootBudgetActivity(RootBudgetActivity) error
}
