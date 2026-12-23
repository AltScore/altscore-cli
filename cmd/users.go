package cmd

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/AltScore/altscore-cli/internal/client"
	"github.com/AltScore/altscore-cli/internal/output"
	"github.com/spf13/cobra"
)

// `altscore users` manages the tenant's users (HQ-2362): the CLI twin of the Hub's
// Settings -> Users. Every rule lives in Borrower Central (/v1/application/users and
// /v1/application/roles): only user managers (maintainer, sysadmin, superadmin,
// data_entry_admin) write, a role is assigned or removed only at or below the caller's
// own level, roles below level 100 are never assigned, the target must belong to the
// tenant, and the shared workflows@ service user is never touched. The CLI only
// resolves names to ids and renders.

const (
	usersPath = "/v1/application/users"
	rolesPath = "/v1/application/roles"
)

type tenantRole struct {
	ID          string `json:"id"`
	Key         string `json:"key"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Level       *int   `json:"level,omitempty"`
}

type tenantUser struct {
	ID    string `json:"id"`
	Email string `json:"email"`
}

func makeUsersGroupCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "users",
		Short: "Manage the tenant's users: list, invite, roles, resend invitation, remove",
		Long: `Manage the users of the current tenant, like Settings -> Users in the Hub.

  list            users with their roles and status (active | invited | disabled)
  roles           roles you can assign (--all: the whole catalogue)
  invite          invite by email with one or more roles; Frontegg sends the email
  add-roles       give roles to a user
  remove-roles    take roles from a user
  resend-invite   send the invitation email again to a user who has not accepted it
  remove          remove a user from the tenant

Roles are given with --role, by name ("Risk Manager"), key (risk_manager) or id;
repeat the flag for several. A user is given by id or email.

Writes need a person's credentials (a personal API token, not a tenant
integration key) with a user-manager role (maintainer, sysadmin, superadmin or
data_entry_admin). Roles have a level: a LOWER number is MORE privileged. You can
only assign or remove roles of lower privilege than your highest role (level
strictly greater than yours): a System Admin (100) cannot give or take System
Admin, a Maintainer (20) can. AltScore's internal roles (level below 100) are
never assignable. Everything works as in the Hub's Settings -> Users.
'altscore users roles' lists exactly what you can assign, and every refusal says
which role was refused, your highest role, and who can do it instead.`,
	}
	group.AddCommand(
		makeUsersListCmd(),
		makeUsersRolesCmd(),
		makeUsersInviteCmd(),
		makeUsersRoleChangeCmd(true),
		makeUsersRoleChangeCmd(false),
		makeUsersResendInviteCmd(),
		makeUsersRemoveCmd(),
	)
	return group
}

func makeUsersListCmd() *cobra.Command {
	var noRoles bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the tenant's users with their roles and status",
		Long: `List the tenant's users. Each one carries its roles in this tenant
({id, key, name, description, level}) and its status: active, invited (has not
accepted the invitation yet) or disabled. --no-roles skips the role lookup.`,
		Example: `  altscore users list
  altscore users list --no-roles`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			path := usersPath
			if !noRoles {
				path += "?include-roles=true"
			}
			data, _, err := c.Do("GET", "borrower_central", path, nil)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
	cmd.Flags().BoolVar(&noRoles, "no-roles", false, "Skip roles and status (one call fewer)")
	return cmd
}

func makeUsersRolesCmd() *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "roles",
		Short: "List the roles you can assign",
		Long: `List the roles you can assign: level 100 or above and of lower privilege
than your highest role (level strictly greater than yours; a lower level is more
privileged). It is exactly what 'invite' and 'add-roles' accept from you. --all
adds the roles the tenant's users already hold and your own, to name them.`,
		Example: `  altscore users roles
  altscore users roles --all`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			path := rolesPath
			if all {
				path += "?assignable=false"
			}
			data, _, err := c.Do("GET", "borrower_central", path, nil)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "The whole role catalogue, not only what you can assign")
	return cmd
}

func makeUsersInviteCmd() *cobra.Command {
	var email, name string
	var roles []string
	cmd := &cobra.Command{
		Use:   "invite",
		Short: "Invite a user to the tenant with roles",
		Long: `Invite a user by email with one or more roles. Frontegg sends the
invitation email; the user shows as "invited" in 'users list' until they accept it.
An email that already belongs to a user of the tenant is refused: change that
user's roles with add-roles / remove-roles instead.`,
		Example: `  altscore users invite --email ana@example.com --role "Risk Manager" --role "Data Entry"
  altscore users invite --email ana@example.com --role risk_manager --name "Ana"`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(email) == "" {
				return fmt.Errorf("--email is required")
			}
			if len(roles) == 0 {
				return fmt.Errorf("at least one --role is required (see 'altscore users roles')")
			}
			c, err := loadClient()
			if err != nil {
				return err
			}
			roleIDs, err := resolveRoleIDs(c, roles)
			if err != nil {
				return err
			}
			body := map[string]any{"email": strings.TrimSpace(email), "roleIds": roleIDs}
			if name != "" {
				body["name"] = name
			}
			data, _, err := c.Do("POST", "borrower_central", usersPath, body)
			if err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "Invitation sent to %s.\n", strings.TrimSpace(email))
			return output.RawJSON(data)
		},
	}
	cmd.Flags().StringVar(&email, "email", "", "Email of the user to invite (required)")
	cmd.Flags().StringArrayVar(&roles, "role", nil, "Role name, key or id (repeat for several; at least one)")
	cmd.Flags().StringVar(&name, "name", "", "Display name (optional)")
	return cmd
}

func makeUsersRoleChangeCmd(add bool) *cobra.Command {
	use, short, method, verb := "remove-roles <user>", "Take roles from a user", "DELETE", "Removed"
	if add {
		use, short, method, verb = "add-roles <user>", "Give roles to a user", "POST", "Added"
	}
	var roles []string
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Long: short + `. <user> is a user id or email of this tenant. Roles go with
--role (name, key or id; repeat for several). Only roles at or below your own
privilege can be changed.`,
		Example: fmt.Sprintf(`  altscore users %s ana@example.com --role "Risk Manager"`, strings.Fields(use)[0]),
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(roles) == 0 {
				return fmt.Errorf("at least one --role is required")
			}
			c, err := loadClient()
			if err != nil {
				return err
			}
			user, err := resolveTenantUser(c, args[0])
			if err != nil {
				return err
			}
			roleIDs, err := resolveRoleIDs(c, roles)
			if err != nil {
				return err
			}
			path := usersPath + "/" + url.PathEscape(user.ID) + "/roles"
			if _, _, err := c.Do(method, "borrower_central", path, map[string]any{"roleIds": roleIDs}); err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "%s %d role(s) for %s.\n", verb, len(roleIDs), user.Email)
			return nil
		},
	}
	cmd.Flags().StringArrayVar(&roles, "role", nil, "Role name, key or id (repeat for several)")
	return cmd
}

func makeUsersResendInviteCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "resend-invite <user>",
		Short:   "Send the invitation email again",
		Long:    `Send the invitation email again to a user (id or email) who has not verified their account yet (the Hub's "Resend confirmation email").`,
		Example: `  altscore users resend-invite ana@example.com`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			user, err := resolveTenantUser(c, args[0])
			if err != nil {
				return err
			}
			if _, _, err := c.Do("POST", "borrower_central", usersPath+"/"+url.PathEscape(user.ID)+"/resend-invite", nil); err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "Invitation sent again to %s.\n", user.Email)
			return nil
		},
	}
}

func makeUsersRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <user>",
		Short: "Remove a user from the tenant",
		Long: `Remove a user (id or email) from the tenant, as the Hub's "Delete user".
Needs a user-manager role. Users hidden from the tenant and the shared workflows
service user are out of reach.`,
		Example: `  altscore users remove ana@example.com`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			user, err := resolveTenantUser(c, args[0])
			if err != nil {
				return err
			}
			_, status, err := c.Do("DELETE", "borrower_central", usersPath+"/"+url.PathEscape(user.ID), nil)
			if err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "Removed %s (HTTP %d).\n", user.Email, status)
			return nil
		},
	}
}

// resolveTenantUser finds a user of the tenant by id or (case-insensitive) email.
func resolveTenantUser(c *client.Client, ref string) (tenantUser, error) {
	data, _, err := c.Do("GET", "borrower_central", usersPath, nil)
	if err != nil {
		return tenantUser{}, err
	}
	var users []tenantUser
	if err := json.Unmarshal(data, &users); err != nil {
		return tenantUser{}, fmt.Errorf("unexpected users response: %w", err)
	}
	return matchTenantUser(users, ref)
}

func matchTenantUser(users []tenantUser, ref string) (tenantUser, error) {
	ref = strings.TrimSpace(ref)
	for _, u := range users {
		if u.ID == ref || strings.EqualFold(u.Email, ref) {
			return u, nil
		}
	}
	return tenantUser{}, fmt.Errorf("no user %q in this tenant (see 'altscore users list')", ref)
}

// resolveRoleIDs maps each --role (id, key or name, case-insensitive) to a role id
// against the whole catalogue, so a role you may not assign reaches the server and
// comes back with the server's reason instead of a vague "not found".
func resolveRoleIDs(c *client.Client, refs []string) ([]string, error) {
	data, _, err := c.Do("GET", "borrower_central", rolesPath+"?assignable=false", nil)
	if err != nil {
		return nil, err
	}
	var catalogue []tenantRole
	if err := json.Unmarshal(data, &catalogue); err != nil {
		return nil, fmt.Errorf("unexpected roles response: %w", err)
	}
	return matchRoleIDs(catalogue, refs)
}

func matchRoleIDs(catalogue []tenantRole, refs []string) ([]string, error) {
	var ids []string
	seen := map[string]bool{}
	for _, ref := range refs {
		ref = strings.TrimSpace(ref)
		var matches []tenantRole
		for _, r := range catalogue {
			if r.ID == ref {
				matches = []tenantRole{r}
				break
			}
			if strings.EqualFold(r.Key, ref) || strings.EqualFold(r.Name, ref) {
				matches = append(matches, r)
			}
		}
		switch len(matches) {
		case 0:
			return nil, fmt.Errorf("unknown role %q (see 'altscore users roles')", ref)
		case 1:
		default:
			names := make([]string, len(matches))
			for i, m := range matches {
				names[i] = fmt.Sprintf("%s (%s)", m.Key, m.ID)
			}
			return nil, fmt.Errorf("role %q is ambiguous: %s; pass the key or id", ref, strings.Join(names, ", "))
		}
		if !seen[matches[0].ID] {
			seen[matches[0].ID] = true
			ids = append(ids, matches[0].ID)
		}
	}
	return ids, nil
}
