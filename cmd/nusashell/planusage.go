package main

import (
	"context"
	"net/http"

	appplanusage "github.com/jahrulnr/nusashell/application/planusage"
	appprovider "github.com/jahrulnr/nusashell/application/provider"
	dtransport "github.com/jahrulnr/nusashell/infrastructure/delivery/transport"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repohostcredentials "github.com/jahrulnr/nusashell/infrastructure/repository/hostcredentials"
	servicefavicon "github.com/jahrulnr/nusashell/infrastructure/service/favicon"
	serviceplanusage "github.com/jahrulnr/nusashell/infrastructure/service/planusage"
)

// newPlanUsage wires the cached provider-usage use case. emit receives the
// shared wire DTO so HTTP and the socket frame serialize the same shape.
func newPlanUsage(lifetime context.Context, agents drepo.Agent, providers drepo.Provider, credentials appprovider.CredentialResolver, quota dservice.AgentQuotaSource, emit func(payload any)) *appplanusage.App {
	var notify func(appplanusage.Reading)
	if emit != nil {
		notify = func(reading appplanusage.Reading) {
			emit(dtransport.MarshalPlanUsage(reading))
		}
	}
	return appplanusage.New(appplanusage.Deps{
		Agents:      agents,
		Providers:   providers,
		Credentials: credentials,
		Source:      serviceplanusage.New(&http.Client{}, repohostcredentials.New(), serviceplanusage.Options{Quota: quota}),
		Favicons:    servicefavicon.New(&http.Client{}),
		Notify:      notify,
		Lifetime:    lifetime,
	})
}
