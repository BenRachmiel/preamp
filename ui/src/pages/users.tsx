import { useEffect, useState } from "preact/hooks"
import { adminApi, type User } from "../lib/api"

export function UsersPage() {
  const [users, setUsers] = useState<User[] | null>(null)
  const [error, setError] = useState("")

  const load = () => adminApi.listUsers().then(setUsers)
  const run = (action: Promise<unknown>) =>
    action.then(load).then(() => setError(""), (e) => setError(e.message))

  useEffect(() => {
    load().catch((e) => setError(e.message))
  }, [])

  function remove(user: User) {
    if (window.confirm(`Remove ${user.name}? Their credentials, stars, playlists and history are deleted.`)) {
      run(adminApi.deleteUser(user.id))
    }
  }

  return (
    <div class="flex flex-col gap-4">
      <div>
        <h2 class="text-xl font-semibold tracking-tight">Users</h2>
        <p class="text-sm text-muted-foreground">New sign-ins wait here for approval</p>
      </div>

      {error && <p class="text-sm text-destructive">{error}</p>}

      <div class="rounded-lg border overflow-hidden">
        <table class="w-full text-sm">
          <tbody>
            {users?.map((u) => (
              <tr key={u.id} class="border-b last:border-b-0">
                <td>
                  <div class="flex items-center gap-2 font-medium">
                    {u.name}
                    {u.status === "pending" && (
                      <span class="rounded-md px-2 py-0.5 text-xs badge-legacy">pending</span>
                    )}
                    {u.status === "disabled" && <span class="text-xs text-destructive">disabled</span>}
                  </div>
                  <div class="text-xs text-muted-foreground break-all">
                    {[u.superadmin ? "superadmin" : u.role, u.email].filter(Boolean).join(" · ")}
                  </div>
                </td>
                <td class="text-right">
                  {!u.locked && (
                    <div class="inline-flex flex-wrap justify-end gap-2">
                      {u.status === "active" ? (
                        <button type="button" onClick={() => run(adminApi.updateUser(u.id, { status: "disabled" }))} class="btn btn-secondary btn-sm">
                          Disable
                        </button>
                      ) : (
                        <button type="button" onClick={() => run(adminApi.updateUser(u.id, { status: "active" }))} class="btn btn-primary btn-sm">
                          {u.status === "pending" ? "Approve" : "Enable"}
                        </button>
                      )}
                      {!u.roleLocked && (
                        <button type="button" onClick={() => run(adminApi.updateUser(u.id, { role: u.role === "admin" ? "listener" : "admin" }))} class="btn btn-secondary btn-sm">
                          {u.role === "admin" ? "Remove admin" : "Make admin"}
                        </button>
                      )}
                      <button type="button" onClick={() => remove(u)} class="btn btn-ghost-danger btn-sm">
                        Remove
                      </button>
                    </div>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  )
}
