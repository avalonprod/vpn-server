package templates

import _ "embed"

//go:embed activation.html
var Activation string

//go:embed invite.html
var Invite string

//go:embed password_changed.html
var PasswordChanged string

//go:embed password_reset.html
var PasswordReset string

//go:embed subscription.html
var Subscription string

//go:embed connect.html
var Connect string

//go:embed plan_request.html
var PlanRequest string
