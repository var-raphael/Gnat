(function () {
	"use strict";

	if (window.__gnatInitialized) {
		return;
	}
	window.__gnatInitialized = true;

	var scriptTag = document.currentScript;
	var siteKey = scriptTag ? scriptTag.getAttribute("data-site-key") : null;
	var endpoint = scriptTag ? scriptTag.src.replace(/\/tracker\.js.*$/, "/api/event") : "/api/event";

	if (!siteKey) {
		console.warn("gnat: no data-site-key set on tracker script tag, tracking disabled");
		return;
	}

	var INACTIVITY_THRESHOLD = 30000; // 30s idle = no longer "active"
	// Max ms credited for any single gap between activity events — see
	// updateActiveTime's doc comment for why this exists.
	var ACTIVITY_GAP_CAP = 2000;
	var currentPath = location.pathname;
	var activeTime = 0;
	var lastActivityTime = Date.now();
	var isActive = true;
	var inactivityTimer = null;
	var pageLeft = false;
	var previousUrl = null; // the in-app page we navigated from, for 404 reports
	var notFoundPath = null; // path already reported as a 404, so it's sent once

	// --- identity ---

	function getDistinctId() {
		var key = "_gnat_id";
		try {
			var id = localStorage.getItem(key);
			if (!id) {
				id = generateId();
				localStorage.setItem(key, id);
			}
			return id;
		} catch (e) {
			return generateId();
		}
	}

	function generateId() {
		return "xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx".replace(/[xy]/g, function (c) {
			var r = (Math.random() * 16) | 0;
			var v = c === "x" ? r : (r & 0x3) | 0x8;
			return v.toString(16);
		});
	}

	var distinctId = getDistinctId();

	// --- sending ---

	// useBeacon: sendBeacon survives page unload in a way fetch is not
	// guaranteed to. Used for pageview_end/leave. Falls back to fetch with
	// keepalive if sendBeacon is unavailable or the browser rejects it.
	// Note: sendBeacon cannot carry custom headers, so for beacon sends the
	// API key travels in the JSON body instead of the X-API-Key header. The
	// server needs to accept the key from either place.
	function send(eventName, properties, useBeacon) {
		var payload = {
			event_name: eventName,
			distinct_id: distinctId,
			properties: properties || {},
			timestamp: new Date().toISOString()
		};

		if (useBeacon && navigator.sendBeacon) {
			var beaconPayload = JSON.parse(JSON.stringify(payload));
			beaconPayload.api_key = siteKey;
			var blob = new Blob([JSON.stringify(beaconPayload)], { type: "text/plain" });
			var sent = navigator.sendBeacon(endpoint, blob);
			if (sent) return;
			// fall through to fetch if the beacon was rejected
		}

		fetch(endpoint, {
			method: "POST",
			headers: {
				"Content-Type": "application/json",
				"X-API-Key": siteKey
			},
			body: JSON.stringify(payload),
			keepalive: true
		}).catch(function () {
			// silently drop network errors, analytics should never break the page
		});
	}

	// --- active time tracking ---
	// Tracks real engaged time (mouse move, scroll, click, keypress, touch),
	// not just "tab was open." A background tab does not accumulate time.
	//
	// Activity is event-driven, not polled — there's no timer firing every
	// second to check "are they still here." That means the gap between
	// two activity events (e.g. one mousemove, then silence while reading,
	// then the next mousemove) is unknown: the person could have been
	// reading the whole time, or could have wandered off and only nudged
	// the mouse right at the end. Crediting the *entire* gap as active
	// time (as long as it's under INACTIVITY_THRESHOLD) overcounts real
	// engagement — a 12s silent gap followed by one mousemove would add a
	// full 12s, even though we have no evidence they were engaged for
	// more than that one instant. ACTIVITY_GAP_CAP bounds how much of any
	// single gap can be credited, so idle gaps under the inactivity
	// threshold no longer inflate the total.
	function updateActiveTime() {
		if (isActive && document.visibilityState === "visible") {
			var now = Date.now();
			var delta = now - lastActivityTime;
			if (delta > 0) {
				activeTime += Math.min(delta, ACTIVITY_GAP_CAP);
			}
			lastActivityTime = now;
		}
	}

	function markActive() {
		var now = Date.now();
		if (!isActive) {
			isActive = true;
			lastActivityTime = now;
		} else {
			updateActiveTime();
		}
		clearTimeout(inactivityTimer);
		inactivityTimer = setTimeout(markInactive, INACTIVITY_THRESHOLD);
	}

	function markInactive() {
		if (isActive) {
			updateActiveTime();
			isActive = false;
		}
	}

	// --- pageview lifecycle ---

	var HEARTBEAT_INTERVAL = 30000; // 30s, keeps live-visitor tracking fresh
	var heartbeatTimer = null;

	function sendHeartbeat() {
		if (document.visibilityState === "visible" && !pageLeft) {
			send("heartbeat", { path: currentPath });
		}
	}

	function startHeartbeat() {
		clearInterval(heartbeatTimer);
		heartbeatTimer = setInterval(sendHeartbeat, HEARTBEAT_INTERVAL);
	}

	function trackPageview() {
		send("pageview", {
			path: location.pathname,
			referrer: document.referrer || null
		});
	}

	function trackPageviewEnd() {
		updateActiveTime();
		var seconds = Math.round(activeTime / 1000);
		send("pageview_end", {
			path: currentPath,
			timespent: seconds
		}, true);
	}

	// --- page speed and 404s ---
	//
	// Both come from the browser's navigation timing entry, which only
	// exists for the page the browser actually loaded; client-side route
	// changes don't produce one, so they're neither timed nor checked.

	function navigationEntry() {
		try {
			var entries = performance.getEntriesByType("navigation");
			return entries && entries.length ? entries[0] : null;
		} catch (e) {
			return null;
		}
	}

	// Milliseconds from navigation start to the end of the load event,
	// or 0 when the browser can't say.
	function pageLoadTime() {
		var nav = navigationEntry();
		if (nav && nav.loadEventEnd > 0) {
			// a prerendered page counts from when it was shown
			return Math.round(nav.loadEventEnd - (nav.activationStart || 0));
		}
		var t = performance && performance.timing;
		if (t && t.loadEventEnd > 0 && t.navigationStart > 0) {
			return t.loadEventEnd - t.navigationStart;
		}
		return 0;
	}

	function trackPageLoad() {
		var ms = pageLoadTime();
		// 0 means no real measurement; ten minutes means the tab sat in
		// the background mid-load. Neither says anything about the page.
		if (ms <= 0 || ms > 600000) return;
		send("page_load", { path: currentPath, load_ms: ms });
	}

	// Reports the current page as a 404. Called automatically when the
	// browser says the page itself was a 404, and by gnat.notFound() for
	// sites that render their 404 page in the browser.
	function trackNotFound() {
		if (notFoundPath === currentPath) return;
		notFoundPath = currentPath;
		send("page_not_found", {
			path: currentPath,
			referrer: previousUrl || document.referrer || null
		});
	}

	function whenLoaded(fn) {
		if (document.readyState === "complete") {
			setTimeout(fn, 0);
		} else {
			// setTimeout so the load event has finished and loadEventEnd is set
			window.addEventListener("load", function () { setTimeout(fn, 0); });
		}
	}

	function handleRouteChange() {
		var newPath = location.pathname;
		if (newPath === currentPath) return;

		trackPageviewEnd();

		previousUrl = location.origin + currentPath;
		notFoundPath = null;
		currentPath = newPath;
		activeTime = 0;
		lastActivityTime = Date.now();
		isActive = true;
		pageLeft = false;

		// let location.href settle before reading it again for the new pageview
		setTimeout(trackPageview, 0);
	}

	function handlePageLeave() {
		if (pageLeft) return;
		pageLeft = true;
		trackPageviewEnd();
	}

	// --- wire up ---

	trackPageview();
	startHeartbeat();

	// responseStatus is the HTTP status of the page itself. Browsers
	// that don't expose it leave it undefined, so nothing is reported;
	// those sites can call gnat.notFound() from their 404 page instead.
	var firstNav = navigationEntry();
	if (firstNav && firstNav.responseStatus === 404) {
		trackNotFound();
	}
	whenLoaded(trackPageLoad);

	var activityEvents = ["mousedown", "mousemove", "keypress", "scroll", "touchstart", "click"];
	activityEvents.forEach(function (evt) {
		document.addEventListener(evt, markActive, { passive: true });
	});

	document.addEventListener("visibilitychange", function () {
		if (document.visibilityState === "hidden") {
			markInactive();
		} else {
			// Coming back from a hidden tab is a fresh start, not a
			// continuation — time spent on another tab must never be
			// credited to this page. markActive()'s "already active"
			// branch calls updateActiveTime(), which would otherwise
			// credit the gap since lastActivityTime was last set
			// (i.e. before the tab was switched away), even capped at
			// ACTIVITY_GAP_CAP. Forcing isActive false first makes
			// markActive() take its "starting fresh" branch instead,
			// which resets lastActivityTime without crediting anything.
			isActive = false;
			markActive();
		}
	});

	window.addEventListener("beforeunload", handlePageLeave, { capture: true });
	window.addEventListener("pagehide", handlePageLeave, { passive: true });

	inactivityTimer = setTimeout(markInactive, INACTIVITY_THRESHOLD);

	// SPA route changes: patch pushState/replaceState since browsers fire
	// no native event for them, plus popstate for back/forward.
	var originalPushState = history.pushState;
	history.pushState = function () {
		originalPushState.apply(history, arguments);
		handleRouteChange();
	};

	var originalReplaceState = history.replaceState;
	history.replaceState = function () {
		originalReplaceState.apply(history, arguments);
		handleRouteChange();
	};

	window.addEventListener("popstate", handleRouteChange, { passive: true });

	function trackOutboundClick(event) {
		if (event.type === "auxclick" && event.button !== 1) return;
		var link = event.target && event.target.closest ? event.target.closest("a[href]") : null;
		if (!link || (link.protocol !== "http:" && link.protocol !== "https:")) return;
		if (link.host === location.host) return;
		send("outbound_click", {
			path: currentPath,
			url: link.protocol + "//" + link.host + link.pathname
		}, true);
	}

	document.addEventListener("click", trackOutboundClick, true);
	document.addEventListener("auxclick", trackOutboundClick, true);

	// --- public API ---

	window.gnat = {
		// Report the current page as a 404. Call it from a 404 page that
		// the browser renders itself (a single-page app's "not found"
		// view), where the server answered 200. Safe to call more than
		// once per page: it only counts once.
		notFound: function () {
			trackNotFound();
		},
		track: function (eventName, properties) {
			if (!eventName) {
				console.warn("gnat: track() requires an event name");
				return;
			}
			// Tag every custom event with the page it fired on, so the
			// dashboard's drill-down can attribute events to a specific
			// page. A caller-supplied "path" property wins.
			var props = { path: currentPath };
			if (properties) {
				for (var k in properties) {
					if (Object.prototype.hasOwnProperty.call(properties, k)) {
						props[k] = properties[k];
					}
				}
			}
			send(eventName, props);
		}
	};
})();
