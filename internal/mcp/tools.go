package mcp

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/var-raphael/gnat/internal/query"
)

type dateRangeInput struct {
	From string `json:"from,omitempty" jsonschema:"start date, YYYY-MM-DD, inclusive. Omit for the last 7 days."`
	To   string `json:"to,omitempty" jsonschema:"end date, YYYY-MM-DD, inclusive. Omit to default to today."`
	Site string `json:"site,omitempty" jsonschema:"which tracked site to read, by domain (see list_sites). Omit for the default site."`
}

// scopeSite limits db to the site an agent asked for, turning "no such
// site" into a message the agent can act on.
func scopeSite(db *gorm.DB, site string) (*gorm.DB, error) {
	scoped, _, err := query.ScopeToSite(db, site)
	if errors.Is(err, query.ErrUnknownSite) {
		return nil, fmt.Errorf("unknown site %q: call list_sites to see the tracked sites", site)
	}
	return scoped, err
}

// ---- get_site_health --------------------------------------------------------

type siteHealthInput struct {
	From        string  `json:"from,omitempty" jsonschema:"start date, YYYY-MM-DD, inclusive. Omit for the last 7 days."`
	To          string  `json:"to,omitempty" jsonschema:"end date, YYYY-MM-DD, inclusive. Omit to default to today."`
	Site        string  `json:"site,omitempty" jsonschema:"which tracked site to read, by domain (see list_sites). Omit for the default site."`
	SlowSeconds float64 `json:"slow_seconds,omitempty" jsonschema:"flag page loads slower than this many seconds. Omit for the instance default (5 unless the owner changed it)."`
}

func getSiteHealth(db *gorm.DB, defaultSlowMS int64) sdk.ToolHandlerFor[siteHealthInput, query.HealthReport] {
	return func(ctx context.Context, req *sdk.CallToolRequest, in siteHealthInput) (*sdk.CallToolResult, query.HealthReport, error) {
		from, to, err := query.ParseDateRange(in.From, in.To)
		if err != nil {
			return nil, query.HealthReport{}, err
		}
		db, err := scopeSite(db, in.Site)
		if err != nil {
			return nil, query.HealthReport{}, err
		}
		slowMS := defaultSlowMS
		if in.SlowSeconds > 0 {
			slowMS = query.ClampSlowThresholdMS(int64(in.SlowSeconds * 1000))
		}
		report, err := query.GetHealth(db, from, to, slowMS)
		if err != nil {
			return nil, query.HealthReport{}, err
		}
		report.DefaultSlowThresholdMS = defaultSlowMS
		return nil, report, nil
	}
}

// ---- list_sites ------------------------------------------------------------

type listSitesInput struct{}

type listSitesOutput struct {
	Sites []query.SitePoint `json:"sites" jsonschema:"every tracked site; the first is the default used when a tool is called without a site"`
}

func listSites(db *gorm.DB) sdk.ToolHandlerFor[listSitesInput, listSitesOutput] {
	return func(ctx context.Context, req *sdk.CallToolRequest, in listSitesInput) (*sdk.CallToolResult, listSitesOutput, error) {
		sites, err := query.GetSites(db)
		if err != nil {
			return nil, listSitesOutput{}, err
		}
		return nil, listSitesOutput{Sites: sites}, nil
	}
}

func (d dateRangeInput) parse() (time.Time, time.Time, error) {
	return query.ParseDateRange(d.From, d.To)
}

// ---- get_traffic_overview ------------------------------------------------

type trafficOverviewOutput struct {
	Summary         query.StatsSummary          `json:"summary" jsonschema:"today-vs-yesterday headline numbers: unique visitors, pageviews, bounce rate, etc. Always today vs yesterday regardless of the requested range."`
	PageviewsByDay  []query.PageviewPoint        `json:"pageviews_by_day" jsonschema:"daily pageview counts across the requested range"`
	TopPages        []query.PagePoint            `json:"top_pages" jsonschema:"most-viewed paths in the requested range"`
	TopReferrers    []query.ReferrerPoint        `json:"top_referrers" jsonschema:"referring domains, excluding direct traffic"`
	TrafficSources  []query.TrafficSourcePoint   `json:"traffic_sources" jsonschema:"traffic bucketed into direct/google/social/email/referral"`
	Countries       []query.CountryPoint         `json:"countries" jsonschema:"visitor breakdown by country code"`
	Devices         []query.DevicePoint          `json:"devices" jsonschema:"visitor breakdown by device type"`
	Browsers        []query.BrowserPoint         `json:"browsers" jsonschema:"visitor breakdown by browser"`
	OS              []query.OSPoint              `json:"os" jsonschema:"visitor breakdown by operating system"`
	Outbound        []query.OutboundPoint        `json:"outbound_links" jsonschema:"most-clicked links leaving the site"`
}

func getTrafficOverview(db *gorm.DB) sdk.ToolHandlerFor[dateRangeInput, trafficOverviewOutput] {
	return func(ctx context.Context, req *sdk.CallToolRequest, in dateRangeInput) (*sdk.CallToolResult, trafficOverviewOutput, error) {
		from, to, err := in.parse()
		if err != nil {
			return nil, trafficOverviewOutput{}, err
		}
		db, err := scopeSite(db, in.Site)
		if err != nil {
			return nil, trafficOverviewOutput{}, err
		}

		summary, err := query.ComputeSummary(db, time.Now().UTC())
		if err != nil {
			return nil, trafficOverviewOutput{}, err
		}
		pageviews, err := query.GetPageviewsOverTime(db, from, to)
		if err != nil {
			return nil, trafficOverviewOutput{}, err
		}
		pages, err := query.GetTopPages(db, from, to)
		if err != nil {
			return nil, trafficOverviewOutput{}, err
		}
		referrers, err := query.GetTopReferrers(db, from, to)
		if err != nil {
			return nil, trafficOverviewOutput{}, err
		}
		sources, err := query.GetTrafficSources(db, from, to)
		if err != nil {
			return nil, trafficOverviewOutput{}, err
		}
		countries, err := query.GetCountries(db, from, to)
		if err != nil {
			return nil, trafficOverviewOutput{}, err
		}
		devices, err := query.GetDevices(db, from, to)
		if err != nil {
			return nil, trafficOverviewOutput{}, err
		}
		browsers, err := query.GetBrowsers(db, from, to)
		if err != nil {
			return nil, trafficOverviewOutput{}, err
		}

		systems, err := query.GetOS(db, from, to)
		if err != nil {
			return nil, trafficOverviewOutput{}, err
		}
		outbound, err := query.GetOutbound(db, from, to)
		if err != nil {
			return nil, trafficOverviewOutput{}, err
		}

		return nil, trafficOverviewOutput{
			OS:             systems,
			Outbound:       outbound,
			Summary:        summary,
			PageviewsByDay: pageviews,
			TopPages:       pages,
			TopReferrers:   referrers,
			TrafficSources: sources,
			Countries:      countries,
			Devices:        devices,
			Browsers:       browsers,
		}, nil
	}
}

// ---- get_custom_events ---------------------------------------------------

type customEventsOutput struct {
	Events []query.CustomEventPoint `json:"events" jsonschema:"custom events (excludes pageview/heartbeat) with counts and property breakdowns, in the requested range"`
}

func getCustomEvents(db *gorm.DB) sdk.ToolHandlerFor[dateRangeInput, customEventsOutput] {
	return func(ctx context.Context, req *sdk.CallToolRequest, in dateRangeInput) (*sdk.CallToolResult, customEventsOutput, error) {
		from, to, err := in.parse()
		if err != nil {
			return nil, customEventsOutput{}, err
		}
		db, err := scopeSite(db, in.Site)
		if err != nil {
			return nil, customEventsOutput{}, err
		}
		events, err := query.GetCustomEvents(db, from, to)
		if err != nil {
			return nil, customEventsOutput{}, err
		}
		return nil, customEventsOutput{Events: events}, nil
	}
}

// ---- get_funnels ----------------------------------------------------------

type funnelsOutput struct {
	Funnels []query.ComputedFunnel `json:"funnels" jsonschema:"every saved funnel, with each step's count for the requested range"`
}

func getFunnels(db *gorm.DB) sdk.ToolHandlerFor[dateRangeInput, funnelsOutput] {
	return func(ctx context.Context, req *sdk.CallToolRequest, in dateRangeInput) (*sdk.CallToolResult, funnelsOutput, error) {
		from, to, err := in.parse()
		if err != nil {
			return nil, funnelsOutput{}, err
		}
		db, err := scopeSite(db, in.Site)
		if err != nil {
			return nil, funnelsOutput{}, err
		}
		funnels, err := query.GetFunnelResults(db, from, to)
		if err != nil {
			return nil, funnelsOutput{}, err
		}
		return nil, funnelsOutput{Funnels: funnels}, nil
	}
}

// ---- get_retention ---------------------------------------------------------

func getRetention(db *gorm.DB) sdk.ToolHandlerFor[dateRangeInput, query.RetentionResponse] {
	return func(ctx context.Context, req *sdk.CallToolRequest, in dateRangeInput) (*sdk.CallToolResult, query.RetentionResponse, error) {
		from, to, err := in.parse()
		if err != nil {
			return nil, query.RetentionResponse{}, err
		}
		db, err := scopeSite(db, in.Site)
		if err != nil {
			return nil, query.RetentionResponse{}, err
		}
		result, err := query.GetRetention(db, from, to)
		if err != nil {
			return nil, query.RetentionResponse{}, err
		}
		return nil, result, nil
	}
}

// ---- get_live_visitors ------------------------------------------------------

// liveVisitorsInput is intentionally empty: "live" always means right
// now, same as the dashboard's live-visitors card, so there's no date
// range to request.
type liveVisitorsInput struct {
	Site string `json:"site,omitempty" jsonschema:"which tracked site to read, by domain (see list_sites). Omit for the default site."`
}

type liveVisitorsOutput struct {
	Visitors []query.LiveVisitorPoint `json:"visitors" jsonschema:"visitors currently active on the site, right now"`
}

func getLiveVisitors(db *gorm.DB) sdk.ToolHandlerFor[liveVisitorsInput, liveVisitorsOutput] {
	return func(ctx context.Context, req *sdk.CallToolRequest, in liveVisitorsInput) (*sdk.CallToolResult, liveVisitorsOutput, error) {
		db, err := scopeSite(db, in.Site)
		if err != nil {
			return nil, liveVisitorsOutput{}, err
		}
		visitors, err := query.GetLiveVisitors(db)
		if err != nil {
			return nil, liveVisitorsOutput{}, err
		}
		return nil, liveVisitorsOutput{Visitors: visitors}, nil
	}
}

// ---- get_bot_traffic -------------------------------------------------------

type botTrafficInput struct {
	From    string   `json:"from,omitempty" jsonschema:"start date, YYYY-MM-DD, inclusive. Omit for the last 7 days."`
	To      string   `json:"to,omitempty" jsonschema:"end date, YYYY-MM-DD, inclusive. Omit to default to today."`
	Site    string   `json:"site,omitempty" jsonschema:"which tracked site to read, by domain (see list_sites). Omit for the default site."`
	Bot     []string `json:"bot,omitempty" jsonschema:"only these bots, by exact name as listed in all_bots"`
	Country []string `json:"country,omitempty" jsonschema:"only these two-letter country codes"`
	Path    []string `json:"path,omitempty" jsonschema:"only these paths; end with * to match a prefix, e.g. /blog/*"`
}

func getBotTraffic(db *gorm.DB) sdk.ToolHandlerFor[botTrafficInput, query.BotStats] {
	return func(ctx context.Context, req *sdk.CallToolRequest, in botTrafficInput) (*sdk.CallToolResult, query.BotStats, error) {
		from, to, err := query.ParseDateRange(in.From, in.To)
		if err != nil {
			return nil, query.BotStats{}, err
		}
		db, err := scopeSite(db, in.Site)
		if err != nil {
			return nil, query.BotStats{}, err
		}
		// Cleaned as DetailFilters so bots and visitors bound input alike.
		f := query.DetailFilters{Country: in.Country, Path: in.Path}.Cleaned()
		stats, err := query.GetBotStats(db, from, to, query.BotFilters{
			Bot:     in.Bot,
			Country: f.Country,
			Path:    f.Path,
		})
		if err != nil {
			return nil, query.BotStats{}, err
		}
		return nil, stats, nil
	}
}

// ---- get_filtered_stats ----------------------------------------------------

type filteredStatsInput struct {
	From          string   `json:"from,omitempty" jsonschema:"start date, YYYY-MM-DD, inclusive. Omit for the last 7 days."`
	To            string   `json:"to,omitempty" jsonschema:"end date, YYYY-MM-DD, inclusive. Omit to default to today."`
	Site          string   `json:"site,omitempty" jsonschema:"which tracked site to read, by domain (see list_sites). Omit for the default site."`
	Path          []string `json:"path,omitempty" jsonschema:"pages; end with * to match a prefix, e.g. /blog/*"`
	Country       []string `json:"country,omitempty" jsonschema:"two-letter country codes, e.g. NG"`
	Referrer      []string `json:"referrer,omitempty" jsonschema:"referring hosts, e.g. chatgpt.com, or Direct"`
	Device        []string `json:"device,omitempty" jsonschema:"desktop, mobile or tablet"`
	Browser       []string `json:"browser,omitempty" jsonschema:"browser names, e.g. Chrome"`
	OS            []string `json:"os,omitempty" jsonschema:"operating system names, e.g. Android"`
	Event         []string `json:"event,omitempty" jsonschema:"only visitors who fired any of these custom events"`
	Outbound      []string `json:"outbound,omitempty" jsonschema:"only visitors who clicked any of these outbound links, e.g. https://github.com/*"`
	IncludeVisits bool     `json:"include_visits,omitempty" jsonschema:"also return individual visits, up to 200"`
}

func getFilteredStats(db *gorm.DB) sdk.ToolHandlerFor[filteredStatsInput, query.Detail] {
	return func(ctx context.Context, req *sdk.CallToolRequest, in filteredStatsInput) (*sdk.CallToolResult, query.Detail, error) {
		from, to, err := query.ParseDateRange(in.From, in.To)
		if err != nil {
			return nil, query.Detail{}, err
		}
		db, err := scopeSite(db, in.Site)
		if err != nil {
			return nil, query.Detail{}, err
		}
		detail, err := query.GetDetail(db, from, to, query.DetailFilters{
			Path:     in.Path,
			Country:  in.Country,
			Referrer: in.Referrer,
			Device:   in.Device,
			Browser:  in.Browser,
			OS:       in.OS,
			Event:    in.Event,
			Outbound: in.Outbound,
		}.Cleaned())
		if err != nil {
			return nil, query.Detail{}, err
		}
		// Left out by default: they are long and rarely needed.
		if !in.IncludeVisits {
			detail.Visits = []query.DetailVisit{}
		}
		return nil, detail, nil
	}
}
