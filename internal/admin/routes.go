package admin

import (
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
)

const adminPrefix = "/api/lineledger/admin"

var adminRoutes = []RouteSpec{
	{Method: "GET", Path: adminPrefix + "/dashboard"},
	{Method: "GET", Path: adminPrefix + "/users"},
	{Method: "PUT", Path: adminPrefix + "/users/{id}"},
	{Method: "POST", Path: adminPrefix + "/users/{id}/site-admin"},
	{Method: "POST", Path: adminPrefix + "/users/{id}/verify-email"},
	{Method: "POST", Path: adminPrefix + "/users/{id}/resend-verification"},
	{Method: "POST", Path: adminPrefix + "/users/{id}/password-reset"},
	{Method: "POST", Path: adminPrefix + "/users/{id}/reset-two-factor"},
	{Method: "POST", Path: adminPrefix + "/users/{id}/disable"},
	{Method: "POST", Path: adminPrefix + "/users/{id}/enable"},
	{Method: "GET", Path: adminPrefix + "/security"},
	{Method: "GET", Path: adminPrefix + "/settings"},
	{Method: "PUT", Path: adminPrefix + "/settings"},
	{Method: "GET", Path: adminPrefix + "/mail"},
	{Method: "PUT", Path: adminPrefix + "/mail"},
	{Method: "POST", Path: adminPrefix + "/mail/test"},
	{Method: "DELETE", Path: adminPrefix + "/mail"},
	{Method: "GET", Path: adminPrefix + "/companies"},
	{Method: "GET", Path: adminPrefix + "/companies/{id}"},
	{Method: "POST", Path: adminPrefix + "/companies/{id}/delete"},
	{Method: "POST", Path: adminPrefix + "/companies/{id}/restore"},
	{Method: "POST", Path: adminPrefix + "/companies/{id}/purge"},
	{Method: "POST", Path: adminPrefix + "/companies/{id}/wipe"},
	{Method: "POST", Path: adminPrefix + "/companies/{id}/payroll-override"},
	{Method: "GET", Path: adminPrefix + "/support"},
	{Method: "GET", Path: adminPrefix + "/support/{id}"},
	{Method: "POST", Path: adminPrefix + "/support/{id}/reply"},
	{Method: "POST", Path: adminPrefix + "/support/{id}/resolve"},
}

// RegisterRoutes mounts the site-admin console API and the staff support desk.
func RegisterRoutes(r *router.Router[*core.RequestEvent], service *Service) {
	r.GET(adminPrefix+"/dashboard", service.handleDashboard)
	r.GET(adminPrefix+"/users", service.handleListUsers)
	r.PUT(adminPrefix+"/users/{id}", service.handleUpdateUser)
	r.POST(adminPrefix+"/users/{id}/site-admin", service.handleToggleSiteAdmin)
	r.POST(adminPrefix+"/users/{id}/verify-email", service.handleVerifyEmail)
	r.POST(adminPrefix+"/users/{id}/resend-verification", service.handleResendVerification)
	r.POST(adminPrefix+"/users/{id}/password-reset", service.handleSendPasswordReset)
	r.POST(adminPrefix+"/users/{id}/reset-two-factor", service.handleResetTwoFactor)
	r.POST(adminPrefix+"/users/{id}/disable", service.handleDisableUser)
	r.POST(adminPrefix+"/users/{id}/enable", service.handleEnableUser)
	r.GET(adminPrefix+"/security", service.handleSecurity)
	r.GET(adminPrefix+"/settings", service.handleGetSettings)
	r.PUT(adminPrefix+"/settings", service.handleSaveSettings)
	r.GET(adminPrefix+"/mail", service.handleGetMail)
	r.PUT(adminPrefix+"/mail", service.handleSaveMail)
	r.POST(adminPrefix+"/mail/test", service.handleTestMail)
	r.DELETE(adminPrefix+"/mail", service.handleForgetMail)
	r.GET(adminPrefix+"/companies", service.handleListCompanies)
	r.GET(adminPrefix+"/companies/{id}", service.handleShowCompany)
	r.POST(adminPrefix+"/companies/{id}/delete", service.handleDeleteCompany)
	r.POST(adminPrefix+"/companies/{id}/restore", service.handleRestoreCompany)
	r.POST(adminPrefix+"/companies/{id}/purge", service.handlePurgeCompany)
	r.POST(adminPrefix+"/companies/{id}/wipe", service.handleWipeCompany)
	r.POST(adminPrefix+"/companies/{id}/payroll-override", service.handlePayrollOverride)
	r.GET(adminPrefix+"/support", service.handleAdminSupportList)
	r.GET(adminPrefix+"/support/{id}", service.handleAdminSupportShow)
	r.POST(adminPrefix+"/support/{id}/reply", service.handleAdminSupportReply)
	r.POST(adminPrefix+"/support/{id}/resolve", service.handleAdminSupportResolve)

	r.GET("/api/lineledger/support", service.handleSupportList)
	r.POST("/api/lineledger/support", service.handleSupportCreate)
	r.GET("/api/lineledger/support/{id}", service.handleSupportShow)
	r.POST("/api/lineledger/support/{id}/reply", service.handleSupportReply)
}
