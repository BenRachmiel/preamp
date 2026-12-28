import { signal } from "@preact/signals"
import { useEffect } from "preact/hooks"
import { route, navigate } from "./lib/router"
import { adminApi, ApiError, type Me } from "./lib/api"
import { config } from "./lib/config"
import { Layout } from "./components/layout"
import { CredentialsPage } from "./pages/credentials"
import { LibraryPage } from "./pages/library"
import { UsersPage } from "./pages/users"

const me = signal<Me | null>(null)
const authChecked = signal(false)

export function App() {
  useEffect(() => {
    adminApi.whoami().then(
      (data) => {
        me.value = data
        authChecked.value = true
      },
      (err) => {
        if (err instanceof ApiError && err.status === 401 && !config.noAuth) {
          window.location.href = "/oauth2/sign_in"
          return
        }
        // In noAuth mode, fall back to dev username
        me.value = { username: config.devUsername, status: "active", admin: false }
        authChecked.value = true
      },
    )
  }, [])

  if (!authChecked.value) {
    return (
      <div class="min-h-screen flex items-center justify-center text-muted-foreground">
        Loading...
      </div>
    )
  }

  const { username, status, admin } = me.value!
  if (status !== "active") {
    return (
      <Layout username={username}>
        <p class="text-muted-foreground">
          {status === "pending" ? "An admin has to approve your account." : "Your account is disabled."}
        </p>
      </Layout>
    )
  }

  const page = route.value
  if (page !== "/credentials" && page !== "/library" && !(page === "/users" && admin)) {
    navigate("/credentials")
  }

  return (
    <Layout username={username} admin={admin}>
      {page === "/library" ? <LibraryPage admin={admin} /> : page === "/users" && admin ? <UsersPage /> : <CredentialsPage />}
    </Layout>
  )
}
