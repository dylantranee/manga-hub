# MangaHub test matrix

Every acceptance check, traced to the v3.0 spec and to the evidence that proves it. Use it three ways:

- **Done-check for a PR:** a feature PR is complete when its rows have evidence.
- **Demo script:** rows marked **Demo** are the spec's "Show:" items (section 3); [DEMO.md](DEMO.md) gives their live run order.
- **Report section 3:** the test table is built from these rows, with the real observed result for each. Record observations only from actual runs (13 to 15 Dec), including failures.

Columns:

- **ID**: `F0n-k`, stable once assigned; cite it in PRs and the report.
- **Evidence**: an automated test (`TestName`, package in the section header), `planned: <seam>` until it exists, or `manual` for checks only a human can see.
- **Demo**: part of the live demo.

Owner per section: Van Tran (F01, F02, F03, F06, F07, TUI shell) and Khoi Nguyen (F04, F05, partner screens). The release endpoint rows in F04 are Van Tran's.

## F01 Accounts and login (HTTP)

| ID | Check | Expected | Evidence | Demo |
|---|---|---|---|---|
| F01-1 | Register a new account from the TUI, then log in | 201, then 200 with JWT; TUI opens Manga Browser | `TestRegisterCreatesAccount`, `TestRegisterThenLoginReturnsUsableToken` (cmd/backend); TUI client: `TestRegisterSendsCredentialsAndDecodesUser`, `TestLoginDecodesTokenAndUser` (tui/api); screen flow: manual | yes |
| F01-2 | Log in with a wrong password | 401 envelope; TUI shows the error, stays on Login | `TestLoginRejectsWrongPasswordAndUnknownUserAlike`, `TestLoginRejectsPasswordOverBcryptLimit` (cmd/backend); TUI client: `TestErrorEnvelopeBecomesTypedError` (tui/api); message shown and stays on Login: manual | yes |
| F01-3 | Register an existing username | 409 | `TestRegisterRejectsDuplicateUsername`, `TestUsernamesAreCaseInsensitive` (cmd/backend), `TestCreateRejectsDuplicateUsername`, `TestConcurrentCreateOfSameUsernameSucceedsOnce` (identity/infra) | |
| F01-4 | Register with empty username or too-short password | 400 | `TestRegisterRejectsInvalidInput`, `TestLoginRejectsInvalidBody`, `TestAuthRejectsBodyOverOneMiB` (cmd/backend) | |
| F01-5 | Inspect `users` row after registering | `password_hash` is a bcrypt hash, never the plain password | `TestRegisteredPasswordIsStoredAsBcryptHash` (identity/infra) | |
| F01-6 | Protected call with no token, malformed token, expired token, wrong-key token, `alg:none` | 401 envelope | `TestReleaseRejectsMissingOrBadToken`, `TestVerifyRejectsBadTokens` | |
| F01-7 | User B lists or updates library with own token after user A added entries; also try sending A's user ID in the body | B sees only B's entries; client-supplied user ID ignored | `TestLibraryIsPerUserAndIgnoresBodyUserID` (cmd/backend) | |
| F01-8 | Restart the backend, log in again | Account and library still present | `TestUsersPersistAcrossReopen` (identity/infra); manual, official run 16 Dec | yes |
| F01-9 | Seeded admin from `ADMIN_USERNAME`/`ADMIN_PASSWORD` can log in and release; existing accounts never overwritten or promoted | Admin login 200 with `is_admin`, release 200; reseeding keeps the first password; a regular account with that name stays non-admin | `TestSeededAdminCanLogInAndRelease`, `TestAdminSeedNeverOverwritesExistingUser` (cmd/backend) | |

## F02 Manga discovery (HTTP → gRPC)

| ID | Check | Expected | Evidence | Demo |
|---|---|---|---|---|
| F02-1 | Search by title from the TUI | Matching list; selectable with keyboard | `TestSearchReturnsMatches`; TUI client: `TestSearchSendsBearerTokenAndDecodesManga` (tui/api); keyboard selection: manual | yes |
| F02-2 | Select one record | Details show title, author, genres, status, total chapters, description | TUI client: `TestDetailsReturnsMangaAndXCache`, `TestDetailsUnknownMangaIsNotFound` (tui/api); screen: manual | yes |
| F02-3 | Search with no matches | 200 with empty list; TUI shows "no results" | `TestServerSearchWithNoMatchReturnsEmptyList`, `TestSearchWithNoMatchesReturnsEmptyArray`; TUI client: `TestSearchWithNoMatchesReturnsEmptyList` (tui/api); "no results" text: manual | yes |
| F02-4 | `GET /api/manga/unknown-id` | 404 | `TestDetailsUnknownIDIsNotFound` | |
| F02-5 | Backend reads catalog data only through gRPC | Backend has no catalog DB path or `manga` table | manual (code review) | |
| F02-6 | Stop `cmd/catalog`, search again | 503 within `GRPC_TIMEOUT` (2s); TUI shows a controlled error, no hang | `TestClientEnforcesTimeoutOnSlowServer`, `TestClientReportsUnreachableServerAsUnavailable`, `TestDiscoveryReportsUnavailableCatalog`; TUI request timeout: `TestHangingBackendTimesOutAsUnavailable`, `TestBackendHangingMidBodyTimesOutAsUnavailable`, `TestUnreachableBackendIsUnavailable` (tui/api); manual, official run 16 Dec | yes |

## F03 Library and progress (HTTP + TCP)

| ID | Check | Expected | Evidence | Demo |
|---|---|---|---|---|
| F03-1 | Add a manga to the library | 201; appears in My Library | `TestLibraryAddReturns201AndAppearsInList` (cmd/backend); TUI client: `TestAddToLibrarySendsMangaAndStatus`, `TestLibraryListsEntries` (tui/api); screen: manual | yes |
| F03-2 | Add the same manga again | 409 (unique `(user_id, manga_id)` constraint) | `TestLibraryAddRejectsDuplicate` (cmd/backend, real SQLite primary key) | |
| F03-3 | Add an unknown manga | 404 | `TestLibraryAddRejectsUnknownMangaAndBadInput` (cmd/backend) | |
| F03-4 | Set status to `plan-to-read`, `reading`, `completed`; then `dropped` | First three saved; `dropped` is 400 | `TestLibraryProgressSavesEachStatusAndRejectsDropped`, `TestLibraryAddRejectsUnknownMangaAndBadInput` (cmd/backend) | |
| F03-5 | Set `current_chapter` to 0 and to `total_chapters` | Saved; `version` increases by 1 each time | `TestLibraryProgressSavesChapterBoundsAndBumpsVersion` (cmd/backend) | |
| F03-6 | Set `current_chapter` to -1 and to `total_chapters + 1` | 400 `invalid_chapter`, nothing saved, no TCP event | `TestLibraryProgressRejectsChapterOutOfRange` (cmd/backend); TUI client keeps code/message (`TestUpdateProgressInvalidChapterCarriesCode`, tui/api); display: manual | yes |
| F03-7 | Two TUIs logged in as the same user; A updates chapter | B shows the new chapter without refresh or polling | `TestTCPPublishReachesEverySessionOfTheUser`, `TestTCPBackToBackEventsArriveAsSeparateLines`, `TestLibraryProgressReachesOtherSessionOverTCPButNotOrigin` (cmd/backend, PUT to real TCP server); TUI client: `TestAuthRecordsSessionIDFromAuthOK`, `TestProgressUpdatedIsDeliveredToCallback`, `TestReconnectsAfterServerDropsConnection` (tui/syncclient); manual, official run 16 Dec (two TUIs) | yes |
| F03-8 | User C connected while A updates | C receives nothing | `TestTCPPublishNeverReachesOtherUsers` | yes |
| F03-9 | Session that made the update (`X-Session-ID`) | Not echoed back to itself | publisher seam: `TestTCPPublishSkipsOriginSession`; PUT path: `TestLibraryProgressPublishesCommittedChangeWithSessionID`, `TestLibraryProgressReachesOtherSessionOverTCPButNotOrigin` (cmd/backend); TUI sends the header: `TestUpdateProgressSendsSessionIDAndDecodesEntry`, `TestUpdateProgressWithoutSessionOmitsHeader` (tui/api) | |
| F03-10 | TCP client sends nothing for 5s, or a bad token | Server closes; bad token gets `auth_error` | `TestTCPAuthBadTokenGetsAuthErrorThenClosed`, `TestTCPAuthTokenSignedWithOtherSecretGetsAuthError`, `TestTCPSilentClientClosedAfterAuthTimeout` | |
| F03-11 | One session disconnects, A updates again | Remaining sessions still receive; server keeps running | `TestTCPDisconnectedSessionDoesNotStopDelivery`, `TestTCPSlowSessionDoesNotBlockPublishOrOthers`, `TestTCPSessionThatStopsReadingIsClosedAfterWriteTimeout` | |
| F03-12 | Client receives an event with a `version` not newer than shown | Ignored | `TestEventWithEqualOrOlderVersionIsIgnored`, `TestNewerEventIsApplied`, `TestEventForMangaNotShownIsUnknown`, `TestUpsertAddsNewEntryAndReplacesOnlyWithNewerVersion`, `TestReloadWithOlderVersionKeepsNewerEvent`, `TestReloadWithNewerVersionReplacesAndDropsRemoved` (tui/libraryview) | |
| F03-13 | DB write fails | No TCP event is pushed | `TestUpdateProgressPublishesNothingWhenWriteFails` (library/app) | |

## F04 New-chapter notifications (UDP)

| ID | Check | Expected | Evidence | Demo |
|---|---|---|---|---|
| F04-1 | Two subscribed TUIs; admin triggers a release | Both show an in-app `new_chapter` notification | `TestAdminReleaseReachesUDPSubscribers`, `TestUDPSameUserSessionsAreIndependent` (notification/transport); `TestF5MultipleTerminalsReceiveOnlyWhileSubscribed` (tui/notificationstui, simulated terminals); actual `cmd/tui` via Windows ConPTY, release 1101 | yes |
| F04-2 | A third TUI that never subscribed, or unsubscribed | Receives nothing | `TestUDPSameUserSessionsAreIndependent`, `TestUDPUnsubscribeChecksOwner`, `TestUDPConcurrentSubscriptionsAndBroadcasts` (notification/transport); `TestF5MultipleTerminalsReceiveOnlyWhileSubscribed` (tui/notificationstui); actual `cmd/tui` via Windows ConPTY, releases 1101–1102 | yes |
| F04-3 | Subscribe with an invalid token | `error` reply; address not recorded | `TestUDPRejectsInvalidJWT` (notification/transport); `TestUDPClientReportsRejectedToken` (tui/notificationclient); `TestF5ShowsUDPTokenRejection` (tui/notificationstui) | |
| F04-4 | One subscriber's address is dead | Logged and skipped; others still receive; server does not crash | Closed receiver: `TestUDPContinuesAfterReceiverCloses`; socket write errors at both destinations and later delivery: `TestUDPWriteErrorsTryEverySubscriberAndKeepServing` (notification/transport); actual `cmd/tui` via Windows ConPTY, release 1103 after a direct UDP subscriber was terminated | yes |
| F04-5 | Release as non-admin | 403, catalog not called, nothing sent | `TestReleaseForbiddenForNonAdmin` | |
| F04-6 | Release with bad body (missing, zero, negative, above int32, trailing data) | 400 | `TestReleaseRejectsBadBody` | |
| F04-7 | Release unknown manga, count not greater than current, catalog down | 404, 400, 503; no notification | `TestReleaseMapsCatalogErrors`, `TestReleaseDoesNotNotifyWhenCatalogRejects` | |
| F04-8 | Successful release | 200 with updated manga; notifier called once after `UpdateChapters` | `TestReleaseSucceedsAndNotifies`, `TestReleaseNotifiesAfterCatalogAcceptsIt`; demo trigger `go run ./cmd/release`: `TestReleaseLogsInAsConfiguredAdminAndReleases` (cmd/release), `TestReleaseSendsTotalChaptersAndDecodesManga` (tui/api) | yes |
| F04-9 | Notifier fails during a release | Release still 200; failure logged | `TestReleaseSucceedsWhenNotifierFails` | |

The K02 smoke checks used separate catalog and backend processes, the admin release CLI, and temporary SQLite files. The first run used simulated terminals. A separate run sent keystrokes to the built `cmd/tui` binary in Windows ConPTY. F5 opened Notifications, S subscribed, and U unsubscribed. Both subscribers displayed chapter 1101, and only the remaining subscriber displayed chapter 1102. After F10 and re-login, the new session opened with empty notification history. A test UDP relay captured unsubscribe requests with the original source address and token on F10 and Ctrl+C, and the server acknowledged both. Chapter 1103 reached the surviving TUI after a subscriber connected directly to the backend was terminated.

F04-4 evidence covers two cases. A send to a closed UDP receiver may still succeed, so the closed-receiver checks cover delivery to the remaining subscriber and continued service. The oversized-datagram test checks real write errors, attempts to both destinations, and successful delivery on a subsequent broadcast. Evidence for a socket error at one destination and successful delivery to another in the same broadcast remains pending.

## F05 Live discussion (WebSocket)

| ID | Check | Expected | Evidence | Demo |
|---|---|---|---|---|
| F05-1 | Alice and Bob join `general` and exchange messages | Each sees the other's messages | `TestDiscussionChatWithinRoom`, `TestDiscussionJoinAndLeave` (discussion/transport); `TestK03RoomChatIsolationAndLateJoin` (tui/discussionclient); K04 process smoke | yes |
| F05-2 | Charlie joins another room | Sees nothing from `general` | `TestDiscussionIsolatesRooms`, `TestDiscussionInstancesAreIndependent` (discussion/transport); `TestK03RoomChatIsolationAndLateJoin` (tui/discussionclient); `TestF4CatalogSearchAndGeneralDuringFailure` (tui/discussionstui); K04 process smoke | yes |
| F05-3 | `chat` to a room the connection has not joined | `error` reply; nobody receives it | `TestDiscussionRejectsChatFromNonMember`, `TestDiscussionSameUserConnectionsAreIndependent` (discussion/transport); `TestK03SameJWTLeaveSwitchAndRejoin`, `TestK03BarrierWithSameJWTAndQueuedEvents` (exact same JWT), `TestLeaveBarrierIgnoresSameNameAndOldEvents`, `TestCommandAdmissionAndFIFOAcrossLeave` (tui/discussionclient) | |
| F05-4 | Bob disconnects | Room gets `left`; hub keeps serving Alice | `TestDiscussionDisconnectCleansUpRooms`, `TestDiscussionConcurrentDisconnectAndChat`, `TestDiscussionHeartbeatRemovesUnresponsivePeer`, `TestDiscussionEvictsSlowClient` (discussion/transport); `TestReconnectClearsRoomAfterBadEventOrTimeout`, `TestServerPingAndInboundQueueExhaustion` (tui/discussionclient); `TestF4ReconnectClearsDraftAndRequiresJoin`, `TestF4LogoutCancelsCatalogSearch` (tui/discussionstui); K04 process smoke | yes |
| F05-5 | `/ws` handshake without a token | 401 before upgrade | `TestWebSocketRouteRequiresAuthBeforeUpgrade`, `TestWebSocketInjectedServerShutsDownWithBackend` (cmd/backend); `TestHandshakeAuthFailureAndDialCancellation` (tui/discussionclient) | |
| F05-6 | Messages arrive while the user types | TUI stays responsive | `TestF4ChatWhileTypingNavigationAndDraftIsolation`, `TestF4RedrawCoalescingTimestampAndStaleLogin`, `TestF4ChatViewportAndDraftWhileReadingOlderMessages` (tui/discussionstui); K04 process smoke | yes |
| F05-7 | A new member joins a room with earlier chat | Sees the last 50 messages and a live list of who is in the room; history survives a backend restart | `TestDiscussionReplaysHistoryToNewMember`, `TestDiscussionMemberListFollowsJoinsLeavesAndDisconnects`, `TestDiscussionHistoryKeepsLatestFifty` (discussion/transport); `TestHubHistoryOutlivesTheHubThroughItsStore`, `TestHubRetriesHistoryAfterAStoreReadFailure` (discussion/app); `TestMessageStoreReturnsLatestPerRoomOldestFirst` (discussion/infra); `TestDiscussionHistorySurvivesBackendRestart` (cmd/backend); `TestK03JoinShowsHistoryAndLiveMembers` (tui/discussionclient); `TestF4JoinShowsEarlierChatAndWhoIsHere`, `TestF4KeyboardFlowPresenceLinesAndJoinedRoom` (tui/discussionstui) | yes |

K03 process smoke (Windows, 11 Dec): three test users registered and logged in over HTTP and connected to the built backend. Two users exchanged messages in one room while the third saw only its own room's messages. One user disconnected, the peer in that room received `left`, and both remaining clients could still chat. A console Ctrl+Break signal closed both open WebSockets (unexpected EOF) and the backend exited with status 0 after 7.7 ms. The injected-server integration test covers waiting for handler cleanup, and the discussion transport tests cover waiting for the writer.

K04 process smoke (Windows): the built catalog, backend and three TUI executables ran with temporary databases and separate console sessions. General and One Piece rooms were isolated. Late joining, switching and rejoining cleared the relevant earlier chat. Incoming chat preserved the draft and focus, and F4 kept receiving while hidden. Backend shutdown cleared membership, and after restart each TUI needed an explicit join. F10 logout and Ctrl+C exit produced the expected peer departure events. Two TUIs logged in with the same account retained independent memberships.

K04 review smoke (Windows): the built catalog, backend and one TUI ran with temporary databases. General stayed visible while scrolling the manga list. Page Up, Page Down and End changed the chat viewport while the draft remained intact. After backend shutdown the delivery warning appeared and remained visible through reconnect, then cleared on a confirmed join. The warning was removed on 15 Dec after UAT (rejoining replays recent chat instead), together with its client tests.

## F06 Catalog service (gRPC)

| ID | Check | Expected | Evidence | Demo |
|---|---|---|---|---|
| F06-1 | `.proto` defines `SearchManga`, `GetManga`, `UpdateChapters`; stubs generated | Committed in `proto/catalog/v1` | manual (merged in #3) | |
| F06-2 | Catalog runs as its own process with its own SQLite | `cmd/catalog` owns `manga`; backend owns none of it | manual (`go run ./cmd/catalog` opens `CATALOG_DB_PATH`) | yes |
| F06-3 | A TUI search produces a real gRPC call | Visible in catalog log | manual, official run 16 Dec (`cmd/catalog` logs method, args, code and duration per RPC) | yes |
| F06-4 | `GetManga` with an unknown ID | `NotFound` → 404 | `TestClientMapsStatusCodesToDomainErrors`, `TestServerGetMangaUnknownIDIsNotFound`, `TestDetailsUnknownIDIsNotFound`, `TestReleaseMapsCatalogErrors` | yes |
| F06-5 | `UpdateChapters` with a count not greater than current | `InvalidArgument` → 400 | `TestClientMapsStatusCodesToDomainErrors`, `TestServerUpdateChaptersNotGreaterIsInvalidAndKeepsCount`, `TestServerConcurrentReleasesOfSameCountAcceptOnlyOne`, `TestReleaseMapsCatalogErrors` | |
| F06-6 | Every backend call carries a deadline | Slow or stopped catalog → `Unavailable` within `GRPC_TIMEOUT` | `TestClientEnforcesTimeoutOnSlowServer` | yes |
| F06-7 | Seed import | At least 30 manga across at least 4 genres; imported only when the catalog is empty | `TestImportSeedFillsEmptyCatalog`, `TestImportSeedSkipsNonEmptyCatalog`, `TestCommittedSeedMeetsSpec` | |
| F06-8 | Stop `cmd/catalog`, keep searching, then restart it | Searches return 503 while it is down and 200 again within about 1s of the restart, without restarting the backend | `TestClientRetriesUnreachableCatalogAtLeastEverySecond` (catalog/infra); manual, official run 16 Dec | |

## F07 Redis cache (optional)

| ID | Check | Expected | Evidence | Demo |
|---|---|---|---|---|
| F07-1 | `GET /api/manga/:id` twice | `X-Cache: MISS`, then `HIT` | `TestDetailsCachedInRedis` | yes |
| F07-2 | Release a chapter, then GET again | `MISS` with the new chapter count | `TestReleaseInvalidatesCachedDetails` | yes |
| F07-3 | Wait past `CACHE_TTL` (30s) | `MISS` | manual, official run 16 Dec | |
| F07-4 | Stop Redis, GET | 200 from gRPC, `X-Cache: MISS`; warning logged | `TestDetailsServedFromCatalogWhenRedisDown` | yes |

## TUI and cross-cutting

| ID | Check | Expected | Evidence | Demo |
|---|---|---|---|---|
| X-1 | Navigate every screen by keyboard | Login, Browser, Details, Library, Discussion, Notifications, Connection Status reachable with visible feedback | shell model: `TestShowSwitchesScreenAndRunsOnShowEachTime`, `TestShowUnknownScreenKeepsCurrent`, `TestRegisterRejectsDuplicateName`, `TestShortcutKeysNavigateOnlyWhenAllowed`, `TestActionShortcutRunsItsActionOnlyWhenAllowed` (tui); Library edit form drawn: `TestLibraryEditFormShowsOnlyWhileEditing` (tui/screens), empty Library headers span the table: `TestEmptyLibraryHeadersSpanTheTable` (tui/screens), arrow keys in an empty Library do not freeze: `TestKeysInEmptyLibraryDoNotHang`, rows still editable: `TestEnterOnALibraryRowOpensItsEditor` (tui/screens), Library headers fixed whatever the entries: `TestLibraryHeadersDoNotMoveWhenEntriesArrive`, empty Library says how to add: `TestEmptyLibraryMessageSaysHowToAddManga`, help keys yellow: `TestHelpLinesShowKeysInYellowAndLabelsPlain` (tui/screens), Library boxed like other screens: `TestLibraryIsBoxedLikeTheOtherScreens` (tui/screens); logout clears Login: `TestLoginResetClearsUsernameAndPassword` (tui/screens); Browser help names Ctrl+U clear: `TestBrowserHelpLineNamesCtrlUAndItClearsTheSearch` (tui/screens); F4: `TestF4CatalogSearchAndGeneralDuringFailure`, `TestF4ChatWhileTypingNavigationAndDraftIsolation`, `TestF4GeneralRemainsVisibleWhileMangaScrolls` (tui/discussionstui); F6 navigation and focus: `TestF6NavigationAndImmediateRefresh`, `TestF6VisibilityAndCoalescing` (tui/statusstui); remaining screen checks: manual | yes |
| X-2 | Network events update widgets only on the UI goroutine | No deadlock from the UI goroutine; order preserved | `TestDispatchFromUIGoroutineDoesNotDeadlock`, `TestDispatchFromNetworkGoroutineRunsOnUILoop`, `TestDispatchPreservesCallOrder`, `TestDispatchedPanicGoesToGuard`; F4: `TestF4RedrawCoalescingTimestampAndStaleLogin` (tui/discussionstui); F6: `TestF6VisibilityAndCoalescing`, `TestF6CloseAfterUIStops`, `TestF6DiscardsReadAcrossNavigationAndLogin` (tui/statusstui) | |
| X-3 | TUI log output | Goes to a file under `var/`, never the terminal | manual (`cmd/tui` logs to `var/tui.log`) | |
| X-4 | Connection Status screen | Shows TCP, UDP and WebSocket state | `TestF6StatePresentation`, `TestF6ServerColumnShowsEachAddress`, `TestF6ColorsOnlyTheStatusColumn`, `TestF6LayoutAndSafeText`, `TestF6NavigationAndImmediateRefresh`, `TestF6AutomaticRefresh`, `TestF6VisibilityAndCoalescing`, `TestF6LoginIsolation`, `TestF6CloseWithPendingRefresh`, `TestF6CloseBeforeUIStarts`, `TestF6CloseAfterUIStops`, `TestF6DiscardsReadAcrossNavigationAndLogin`, `TestF6ConcurrentStateChanges`, `TestF6RealReadersAndSessionExpiry` (tui/statusstui); actual executable via Windows ConPTY on 12 Dec, isolated databases, subscription changes, General and Berserk membership, loss/recovery, delivery warning, logout/relogin, expiry and exit 0. Constrained layouts verified with simulated terminals. UAT 15 Dec (macOS, var/rehearsal/UAT-2026-12-15-F6.md): 13/13 pass; F6 then reduced to Protocol, Feature, Server and Status, and the delivery warning removed | yes |
| X-5 | All errors use the JSON envelope, including unknown routes and panics | `{"error":{code,message}}` | `TestUnknownRouteUsesErrorEnvelope`, `TestPanicUsesErrorEnvelope`, `TestMalformedBodyDoesNotExposeGoTypes` | |
| X-6 | Addresses come from configuration | Defaults match CONTRACTS.md; overrides apply; bad durations rejected | `TestLoadUsesContractDefaultsWhenUnset`, `TestLoadReadsEveryVariable`, `TestLoadRejectsBadDurations`, `TestBackendURLsJoinHostWithListenPorts`, `TestBackendURLsDefaultToLocalhost`, `TestLoadDotEnvIgnoresMissingFile`, `TestLoadDotEnvSetsUnsetVarsAndPreservesExisting`, `TestLoadDotEnvRejectsMalformedLine` | |
| X-7 | `go test -race ./...` | Clean | CI `build-vet-test` | |
| X-8 | Fresh clone, follow README only | All three programs start; demo runs | planned: manual (18 Dec) | yes |
