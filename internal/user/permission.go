package user

type Role string

const (
	RoleOwner Role = "owner"
	RoleAdmin Role = "admin"
	RoleUser  Role = "user"
)

func (r Role) Staff() bool { return r == RoleOwner || r == RoleAdmin }
