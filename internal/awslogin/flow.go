package awslogin

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// Request is what the person chose to do.
type Request struct {
	How     string `json:"how"`               // console, create, company, or again: the profile's own way
	Address string `json:"address,omitempty"` // company: the portal's address, or the company's name in it
}

// Status is where the sign-in is.
type Status struct {
	State   string `json:"state"`             // idle, browser (the person is there), choose, done, failed
	URL     string `json:"url,omitempty"`     // browser: the page, to open once more
	Roles   []Role `json:"roles,omitempty"`   // choose: what the company gives the person
	Profile string `json:"profile,omitempty"` // done: the AWS profile that holds it
	Error   string `json:"error,omitempty"`   // failed
}

// Flow is one sign-in at a time, for a window that asks where it is.
type Flow struct {
	Client Client
	// Profile is the AWS profile in use; empty means the default one.
	Profile func() string
	// Done is called with the profile that now holds the sign-in, before the
	// status says so. May be nil.
	Done func(profile string)

	mu      sync.Mutex
	status  Status
	cancel  context.CancelFunc
	turn    int // which sign-in the status is of
	company *Company
}

// Status is where the sign-in is.
func (f *Flow) Status() Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.status
	if s.State == "" {
		s.State = "idle"
	}
	return s
}

// Cancel forgets the sign-in under way.
func (f *Flow) Cancel() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reset()
}

// reset ends what runs and starts a new turn; f.mu is held.
func (f *Flow) reset() int {
	if f.cancel != nil {
		f.cancel()
	}
	f.turn++
	f.cancel, f.company, f.status = nil, nil, Status{}
	return f.turn
}

// set changes the status of a turn, unless another one began.
func (f *Flow) set(turn int, s Status) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.turn != turn {
		return false
	}
	f.status = s
	return true
}

func (f *Flow) end(turn int, profile string, err error) {
	if err != nil {
		f.set(turn, Status{State: "failed", Error: err.Error()})
		return
	}
	if f.Done != nil {
		f.Done(profile)
	}
	f.set(turn, Status{State: "done", Profile: profile})
}

// Start opens the browser and returns; Status says how it goes on. A sign-in
// that was under way is dropped.
func (f *Flow) Start(r Request) error {
	current := f.Profile()
	if current == "" {
		current = "default"
	}
	files := f.Client.Files
	style, portal := StyleConsole, Portal{}
	switch r.How {
	case "console", "create":
	case "company":
		address, err := PortalURL(r.Address)
		if err != nil {
			return err
		}
		style, portal = StyleCompany, Portal{URL: address}
	case "again":
		switch style = files.Style(current); style {
		case StyleConsole:
		case StyleCompany:
			portal = files.Portal(current)
		default:
			return fmt.Errorf("the AWS profile %q has no sign-in to renew", current)
		}
	default:
		return errors.New("there is no such way to sign in")
	}

	f.mu.Lock()
	turn := f.reset()
	ctx, cancel := context.WithCancel(context.Background()) // it outlives the window's request
	f.cancel, f.status = cancel, Status{State: "browser"}
	f.mu.Unlock()
	client := f.Client
	client.Show = func(url string) { f.set(turn, Status{State: "browser", URL: url}) }

	go func() {
		if style == StyleConsole {
			profile := files.Target(current, style)
			f.end(turn, profile, client.Console(ctx, profile, r.How == "create"))
			return
		}
		company, err := client.Company(ctx, portal)
		if err != nil || r.How == "again" {
			f.end(turn, current, err)
			return
		}
		roles, err := client.Roles(ctx, company)
		if err != nil {
			f.end(turn, "", err)
			return
		}
		f.mu.Lock()
		if f.turn == turn {
			f.company = company
			f.status = Status{State: "choose", Roles: roles}
		}
		f.mu.Unlock()
		if len(roles) == 1 {
			f.end(turn, files.Target(current, style), client.Use(files.Target(current, style), company, roles[0]))
		}
	}()
	return nil
}

// Choose takes one of the roles of the status.
func (f *Flow) Choose(account, role string) error {
	f.mu.Lock()
	company, turn, roles := f.company, f.turn, f.status.Roles
	f.mu.Unlock()
	for _, r := range roles {
		if company == nil || r.Account != account || r.Role != role {
			continue
		}
		profile := f.Client.Files.Target(f.Profile(), StyleCompany)
		if err := f.Client.Use(profile, company, r); err != nil {
			return err
		}
		f.end(turn, profile, nil)
		return nil
	}
	return errors.New("that isn't one of your accounts")
}
