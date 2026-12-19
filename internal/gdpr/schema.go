package gdpr

// This file is the single source of truth for what the export contains. The
// same Sections drive data.json (which fields are copied, see pick), the
// data dictionary and the human-readable report, so a field cannot be exported
// without a label and an explanation, and nothing is exported by accident when
// a collection gains a field: it simply is not listed here.
//
// The explanations are written from what the code and the collections do.
// Where that is a best reading rather than a certainty, the final report of the
// change that introduced them lists it for the owner to review.

// Kinds of field. They tell the report how to render a value.
const (
	KindText       = "text"
	KindNumber     = "number"
	KindBoolean    = "boolean"
	KindTimestamp  = "timestamp"
	KindRelation   = "relation" // an internal id pointing at another record
	KindCredential = "credential"
	KindJSON       = "json"
	KindFile       = "file" // file name only, never the file
)

// Field is one exported value.
type Field struct {
	Name, Label, Explanation, Kind string
	// Sensitive values are exported in full in data.json but masked in the
	// human-readable report, which people tend to open on shared screens.
	Sensitive bool
}

// Omission documents something a section deliberately leaves out, and why.
type Omission struct{ Field, Label, Reason string }

// Section is one group of exported records, addressed by a dotted path into
// data.json ("account", "iitc.tokens", ...).
type Section struct {
	Key, Label, Explanation string
	// Single marks a section that is one object rather than a list of rows.
	Single  bool
	Fields  []Field
	Omitted []Omission
}

// MetaField documents a top-level key of data.json that is not a section.
type MetaField struct{ Name, Label, Explanation string }

var metaFields = []MetaField{
	{"format", "Export format version", "Version of the layout of data.json. It changes only if the layout changes in a way that could break software reading the file."},
	{"exportedAt", "Exported at", "When this export was generated (UTC, ISO 8601)."},
	{"notes", "Notes", "Short plain-text reminders of what the export does not contain."},
}

// outsideSections are omissions that belong to no single section.
var outsideSections = []Omission{
	{"mediagress-by-name", "Mediagress rows matched only by Agent name",
		"Media and upload rows that carry your Agent name but are not linked to your account through a verified Ingress identity are not included. The plugin cannot conclusively confirm that IITC reports your actual Agent name, so exporting them could expose another Agent's data. If you uploaded Mediagress items without verifying, you can contact help@ingress.plus."},
	{"uploaded-files", "Contents of uploaded files",
		"Bug report attachments, plugin icons and plugin script files are listed by file name only; the files themselves are not embedded."},
	{"server-logs", "Server logs",
		"Technical server logs are kept for 3 days and then deleted automatically. They are not organised by account, so they are not included."},
	{"backups", "Backups",
		"Backups of the database are kept for 7 days and then rotate out. They are not included. Data you delete stays in backups until they rotate."},
	{"third-party", "Copies held by service providers",
		"Providers that process data for Ingress Plus (Google for sign-in, Cloudflare for delivery of the site, Mailjet for sending email, Telegram for administrator notifications) may hold their own records. They are not included; contact the provider for those."},
}

func ts(name, label, expl string) Field {
	return Field{Name: name, Label: label, Kind: KindTimestamp, Explanation: expl}
}
func txt(name, label, expl string) Field {
	return Field{Name: name, Label: label, Kind: KindText, Explanation: expl}
}
func num(name, label, expl string) Field {
	return Field{Name: name, Label: label, Kind: KindNumber, Explanation: expl}
}
func flag(name, label, expl string) Field {
	return Field{Name: name, Label: label, Kind: KindBoolean, Explanation: expl}
}
func rel(name, label, expl string) Field {
	return Field{Name: name, Label: label, Kind: KindRelation, Explanation: expl}
}
func file(name, label, expl string) Field {
	return Field{Name: name, Label: label, Kind: KindFile, Explanation: expl}
}
func key(name, label, expl string) Field {
	return Field{Name: name, Label: label, Kind: KindCredential, Sensitive: true, Explanation: expl}
}

// id is the Record ID every section has. The explanation says when the ID is
// generated, which differs per section.
func id(when string) Field {
	return txt("id", "Record ID", "Unique internal identifier of this record, generated automatically when "+when+".")
}
func created(what string) Field {
	return ts("created", what, "When this record was created.")
}
func updated() Field {
	return ts("updated", "Last changed", "When this record was last modified.")
}

func ownerOmission(field, owner string) Omission {
	return Omission{field, owner, "Always you, so listing it would only repeat your own account ID."}
}

var (
	secAccount = &Section{
		Key: "account", Single: true, Label: "Your account",
		Explanation: "The profile record of your Ingress Plus account: how you sign in, how your name appears and the settings you chose.",
		Fields: []Field{
			id("your account is created"),
			txt("email", "Email address", "The address of the Google account you sign in with. Used to identify you and, if you opted in, to send newsletter emails."),
			txt("username", "Agent name", "Your Agent name on Ingress Plus. It is shown next to your Badges and uploads and, if your profile is public, in your profile address (/agent/<name>)."),
			txt("display_name", "Display name", "The name of your Google account. It is imported automatically when signing in but is not used by Ingress Plus."),
			txt("faction", "Faction", "The faction you chose (enlightened, resistance or machina). Used to colour your name and logo."),
			txt("avatar", "Avatar URL", "Address of your profile picture, imported automatically from your Google account when you sign in. The picture itself is not stored here."),
			flag("public", "Public profile", "Whether anyone can open your profile page and see your Badges. If No, only you can."),
			flag("supporter", "Supporter", "Whether the site's administrators have marked you as a supporter of Ingress Plus, for example after you have donated via Ko-fi."),
			flag("hasUsernameGlow", "Name glow", "Whether your Agent name is shown with a glow in your faction's colour (a supporter perk you can switch on or off)."),
			flag("newsletterOptIn", "Newsletter emails", "Whether you agreed to receive occasional newsletter emails. Important account emails are sent regardless."),
			txt("verification", "Verification level", "The level (basic, advanced or strong) at which you proved that you own your Ingress Agent name. Empty if you are not verified."),
			flag("verified", "Email verified (software default)", "A standard switch of the account software (PocketBase) that Ingress Plus does not use. This has no relation to the data from the \"verification\" field. It cannot be removed from the account record."),
			flag("emailVisibility", "Email visible (software default)", "A standard switch of the account software (PocketBase) that Ingress Plus does not use. It cannot be removed from the account record."),
			txt("onboardingState", "Onboarding progress", "How far you are in the introduction tour shown after sign-up: not started, in progress, completed or skipped."),
			key("agentStatsApiKey", "Agent Stats API key", "The API key you saved for importing your stats from Agent Stats. Exported in full in data.json."),
			key("theGridApiKey", "The Grid API key", "The API key you saved for importing your stats from The Grid. Exported in full in data.json."),
			key("statsTrackerProApiKey", "Stats Tracker Pro API key", "The API key you saved for importing your stats from Stats Tracker Pro. Exported in full in data.json."),
			created("Account created"),
			updated(),
		},
		Omitted: []Omission{
			{"password", "Password hash", "The account software keeps a password field for every account, but sign-in is through Google, and what it would hold is a one-way hash. It is a security secret, not information about you, so it is not exported."},
			{"tokenKey", "Session signing key", "An internal secret used to sign your login sessions. Exporting it would let anyone holding the file forge sessions in your name."},
		},
	}

	secExternalAuths = &Section{
		Key: "logins.externalAuths", Label: "Linked sign-in providers",
		Explanation: "The outside accounts (Google) linked to your Ingress Plus account for signing in.",
		Fields: []Field{
			txt("provider", "Provider", "The sign-in service, for example google."),
			txt("providerId", "Provider account ID", "Your account's identifier at that provider (not your password). It lets us recognise you when you sign in again."),
			created("Linked on"),
			updated(),
		},
	}

	secAuthOrigins = &Section{
		Key: "logins.authOrigins", Label: "Known sign-in devices",
		Explanation: "The account software remembers a fingerprint of each device you signed in from, to recognise devices it has seen before.",
		Fields: []Field{
			txt("fingerprint", "Device fingerprint", "A short code derived from details of the browser or device you signed in from. It does not contain the details themselves."),
			created("First seen"),
			updated(),
		},
	}

	secBadges = &Section{
		Key: "badges", Label: "Your Badges",
		Explanation: "The Badges you marked as owned on ingress.plus, with the tier you reached.",
		Fields: []Field{
			{Name: "id", Label: "Record ID", Kind: KindText, Explanation: "Unique internal identifier of this record, generated automatically when you mark a Badge as owned, when your stats are imported or when you complete onboarding. Unmarking a Badge deletes the record, so marking it again creates a new ID."},
			rel("badge", "Badge ID", "Internal identifier of the Badge."),
			txt("badgeTitle", "Badge name", "Name of the Badge, looked up for readability. It is not part of your own record."),
			num("tier", "Tier", "The tier of the Badge you own, counted from 0 for the lowest tier (0 = Bronze, 1 = Silver, 2 = Gold, 3 = Platinum, 4 = Onyx). Badges without tiers are stored as 0."),
			flag("hasWings", "Has Recursion wings", "Whether you marked that you have earned Recursion wings for this Badge."),
			created("Added on"),
			updated(),
		},
		Omitted: []Omission{ownerOmission("user", "Owner")},
	}

	secTokens = &Section{
		Key: "iitc.tokens", Label: "IITC device connections",
		Explanation: "One row for each device or browser you connected to your account through the Ingress Plus IITC sideloader.",
		Fields: []Field{
			id("you connect a device"),
			txt("label", "Device label", "A label identifying the browser and operating system, sent automatically by the IITC sideloader when you connected it."),
			ts("last_used_at", "Last used", "When the IITC sideloader on this device last contacted the server."),
			created("Connected on"),
		},
		Omitted: []Omission{
			{"token_hash", "Token hash", "A one-way hash of the secret that authenticates the connection. It is a security credential, not information about you, so it is not exported."},
			ownerOmission("user", "Owner"),
		},
	}

	secPlugins = &Section{
		Key: "iitc.plugins", Label: "IITC plugins you published",
		Explanation: "Plugins you submitted to the Ingress Plus plugin store.",
		Fields: []Field{
			id("you create the plugin"),
			txt("slug", "Short name", "The plugin's short name used in its address; fixed once created."),
			txt("name", "Name", "The plugin's display name."),
			txt("description", "Description", "The description shown in the plugin store."),
			txt("category", "Category", "The category you filed the plugin under."),
			txt("homepage_url", "Homepage", "The web address you gave as the plugin's homepage."),
			file("icon", "Icon file", "File name of the plugin's icon. The image is not included."),
			txt("status", "Review status", "Where the plugin stands in review: draft, pending review, approved, rejected or disabled."),
			rel("current_version", "Current version ID", "Internal identifier of the version that is currently published."),
			created("Created on"),
			updated(),
		},
		Omitted: []Omission{
			{"access", "Access rules", "Lists which Agents may use or are blocked from the plugin, by their IDs. Those IDs are other Agents' personal data, so it is not exported."},
			{"review_notes", "Review notes", "Internal working notes written by the moderators while reviewing the plugin. They are not data you provided and may refer to other people or to moderation procedures, so they are not exported."},
			ownerOmission("author", "Author"),
		},
	}

	secVersions = &Section{
		Key: "iitc.versions", Label: "Versions of your IITC plugins",
		Explanation: "Every version of the plugins you published.",
		Fields: []Field{
			id("you upload the version"),
			rel("plugin", "Plugin ID", "Internal identifier of the plugin this version belongs to."),
			txt("version", "Version", "The version number you gave."),
			txt("changelog", "Changelog", "What you wrote about what changed."),
			file("file", "Script file", "File name of the uploaded script. The script itself is not included."),
			txt("sha256", "Checksum", "A SHA-256 checksum of the uploaded script, used to check it was not altered."),
			txt("status", "Review status", "Whether this version is pending, approved or rejected."),
			created("Uploaded on"),
			updated(),
		},
		Omitted: []Omission{
			{"review_notes", "Review notes", "Internal working notes written by the moderators while reviewing the version. They are not data you provided and may refer to other people or to moderation procedures, so they are not exported."},
		},
	}

	secPlayers = &Section{
		Key: "mediagress.players", Label: "Linked Ingress identities",
		Explanation: "Your in-game Ingress identity as Ingress Plus knows it, linked to your account when you verified. Your Player GUID is never stored as such, only a one-way hash of it.",
		Fields: []Field{
			id("the first upload from your Ingress identity is received"),
			txt("player_hash", "Player GUID hash", "A one-way, keyed hash of your Player GUID, the identifier of your Ingress account that Mediagress uploads send. It identifies your in-game account without revealing the GUID."),
			txt("last_ign", "Last Agent name seen", "Your in-game Agent name the last time an upload from your identity was received."),
			txt("last_faction", "Last faction seen", "Your in-game faction the last time an upload from your identity was received."),
			ts("verified_at", "Verified on", "When this identity was linked to your account."),
			created("First seen"),
			updated(),
		},
		Omitted: []Omission{ownerOmission("user", "Account")},
	}

	secMedias = &Section{
		Key: "mediagress.discoveredMedias", Label: "Media you discovered first",
		Explanation: "Mediagress Media items that were first added to the catalogue by an upload from your linked Ingress identity. They stay in the public catalogue; if you delete your account your name is removed from them.",
		Fields: []Field{
			id("the item is first added to the catalogue"),
			num("url_id", "Catalogue number", "The number of the item in the Mediagress catalogue (the number in its web address)."),
			txt("media_id", "In-game Media ID", "The identifier the game gives the Media item."),
			txt("image_url", "Image address", "Web address of the item's thumbnail image."),
			txt("content_url", "Content address", "Web address the Media item points to."),
			txt("short_description", "Short description", "The short text that came with the item from the game."),
			txt("description", "Description", "A description written by moderators; empty until one is written."),
			ts("released_at", "Release date", "When the game released the item."),
			txt("uploader_ign", "Credited Agent name", "The Agent name the item is credited to (who found it first)."),
			txt("uploader_faction", "Credited faction", "The faction recorded with the credited Agent name."),
			num("level", "Level", "The level of the Media item as reported by the game."),
			flag("approved", "Approved", "Whether the item is shown in the public catalogue."),
			rel("topic", "Topic IDs", "Internal identifiers of the topics moderators filed the item under."),
			rel("destination", "Destination ID", "Internal identifier of the destination moderators filed the item under."),
			{Name: "original_data", Label: "Original upload data", Kind: KindJSON,
				Explanation: "The complete data your plugin sent for this item, excluding your Player GUID. It includes when the item was acquired in your inventory."},
			created("Added on"),
			updated(),
		},
		Omitted: []Omission{ownerOmission("player", "Linked identity")},
	}

	secUploads = &Section{
		Key: "mediagress.uploads", Label: "Your Media upload log",
		Explanation: "One row for each Media item your linked identity uploaded through the Mediagress plugin, including items other Agents had already found.",
		Fields: []Field{
			id("the upload is recorded"),
			txt("media_url_id", "Catalogue number", "The catalogue number of the Media item you uploaded."),
			txt("uploader_ign", "Agent name used", "The Agent name sent with the upload."),
			txt("uploader_faction", "Faction used", "The faction sent with the upload."),
			rel("player", "Linked identity ID", "Internal identifier of the linked Ingress identity the upload is attributed to."),
			created("Uploaded on"),
			updated(),
		},
	}

	secReports = &Section{
		Key: "bugs.reports", Label: "Bug reports you filed",
		Explanation: "Reports you submitted to the Ingress Plus bug tracker.",
		Fields: []Field{
			id("you file the report"),
			txt("title", "Title", "The title you gave the report."),
			txt("description", "Description", "What you wrote about the problem."),
			txt("ingress_version", "Ingress version", "The game version you said you were using."),
			txt("reproduction_steps", "Steps to reproduce", "The steps you described for reproducing the problem."),
			rel("status", "Status ID", "Internal identifier of the report's status (for example open or closed), set by moderators."),
			file("attachments", "Attachments", "File names of images you attached. The images are not included."),
			created("Filed on"),
			updated(),
		},
		Omitted: []Omission{
			ownerOmission("reporter", "Reporter"),
			{"others-comments", "Other Agents' comments and upvotes on your reports", "Comments and upvotes that other Agents left on your reports are those Agents' personal data, so they are not included."},
		},
	}

	secComments = &Section{
		Key: "bugs.comments", Label: "Your bug tracker comments",
		Explanation: "Comments you wrote on bug reports.",
		Fields: []Field{
			id("you post the comment"),
			rel("bug", "Report ID", "Internal identifier of the report you commented on."),
			txt("comment", "Comment", "What you wrote."),
			created("Written on"),
			updated(),
		},
		Omitted: []Omission{ownerOmission("user", "Author")},
	}

	secUpvotes = &Section{
		Key: "bugs.upvotes", Label: "Your bug tracker upvotes",
		Explanation: "Bug reports you upvoted.",
		Fields: []Field{
			id("you upvote the report"),
			rel("bug", "Report ID", "Internal identifier of the report you upvoted."),
			created("Upvoted on"),
			updated(),
		},
		Omitted: []Omission{ownerOmission("user", "Voter")},
	}

	secLetters = &Section{
		Key: "nl1331.letters", Label: "NL-1331 letters you recorded",
		Explanation: "A feature which allows Agents to record their progress on each NL-1331 letter as well as how many Portal Keys they hold for it.",
		Fields: []Field{
			id("you record the letter"),
			txt("letter", "Letter", "The NL-1331 letter (the Portal's name, e.g. NL-1331S) this progress is for."),
			txt("interaction_status", "Interaction status", "Whether you visited or captured this NL-1331 letter, or did not interact with it."),
			num("owned_keys", "Portal Keys owned", "How many Portal Keys you hold for this letter."),
			created("Recorded on"),
			updated(),
		},
		Omitted: []Omission{ownerOmission("user", "Owner")},
	}

	secKeys = &Section{
		Key: "nl1331.visits", Label: "NL-1331 visits you recorded",
		Explanation: "A feature which allows Agents to record which NL-1331 Portal they have visited as well as how many Portal Keys they hold for each Portal.",
		Fields: []Field{
			id("you record the visit"),
			rel("portal", "Portal ID", "Internal identifier of the Portal."),
			txt("portalName", "Portal name", "The Portal's name, looked up for readability. It is not part of your own record."),
			txt("portalGuid", "Portal GUID", "The Portal's Ingress GUID, looked up for readability. It is not part of your own record."),
			txt("interaction_status", "Interaction status", "Whether you visited or captured this NL-1331 Portal, or did not interact with it."),
			num("owned_keys", "Portal Keys owned", "How many Portal Keys you hold for this Portal."),
			created("Recorded on"),
			updated(),
		},
		Omitted: []Omission{ownerOmission("user", "Owner")},
	}
)

// Sections lists every section of data.json, in report order.
var Sections = []*Section{
	secAccount, secExternalAuths, secAuthOrigins, secBadges,
	secTokens, secPlugins, secVersions,
	secPlayers, secMedias, secUploads,
	secReports, secComments, secUpvotes,
	secKeys, secLetters,
}
