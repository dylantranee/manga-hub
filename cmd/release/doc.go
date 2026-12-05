// Command release publishes a new chapter count for one manga as the seeded
// admin, the way the demo triggers a new-chapter notification:
//
//	go run ./cmd/release <manga-id> <total-chapters>
//
// It reads the backend address (BACKEND_HOST, HTTP_ADDR) and the admin
// account (ADMIN_USERNAME, ADMIN_PASSWORD) from the environment and .env,
// logs in, and calls POST /api/admin/manga/:id/release.
//
// Owner: Van Tran.
package main
