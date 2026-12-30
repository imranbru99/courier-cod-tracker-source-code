package app

import "github.com/imranbru99/courier-cod-tracker-source-code/internal/platform"

// Brand is the product description used on every page.
var Brand = platform.Brand{
	Name: "Dakkhata", Tagline: "The parcel and cash book for couriers",
	Description: "Self-hosted courier management software for small delivery companies in Bangladesh: booking, tracking, hubs, rider run sheets, cash on delivery and merchant payouts in one ledger.",
	Repo:        "https://github.com/imranbru99/courier-cod-tracker-source-code",
	Currency:    "৳", CurrencyCode: "BDT",
	Features: []platform.Feature{
		{Icon: "file", Title: "Booking three ways", Text: "On a form with the price beside it, from a CSV file with a check of every line, or through the API. The server works out the price from the rate card of the merchant."},
		{Icon: "code", Title: "Labels that scan", Text: "Barcode, QR code and a tracking number with a check digit, on A6 or with four or eight labels on A4. A mistyped digit is noticed at once."},
		{Icon: "layers", Title: "Hubs and transfer bags", Text: "Scan parcels into a bag, send it with a manifest, scan them out at the other end. What does not arrive is marked missing, with the bag it was in."},
		{Icon: "car", Title: "Run sheets and a phone screen for riders", Text: "Parcels grouped by area, with the cash to collect. The rider sees one stop at a time: call, map, delivered, in part, another day or refused."},
		{Icon: "card", Title: "Cash counted note by note", Text: "At the end of the day the hub counts what the rider brings. A shortage or an excess is booked with a reason and a name."},
		{Icon: "book", Title: "Payouts that happen once", Text: "A statement collects what is ready for a merchant. The owner approves it and enters the payment reference. A parcel can only be on one statement."},
		{Icon: "out", Title: "Returns with a receipt", Text: "Refused parcels and those that used up their attempts travel back by themselves. The merchant signs a return note."},
		{Icon: "clock", Title: "A live control room", Text: "Parcels by state, late and missing ones, riders out with their progress and the cash in their pocket. It follows every scan without a reload."},
		{Icon: "globe", Title: "Tracking for customers", Text: "A public page in English and Bangla. It shows where the parcel is, and no name, phone number, address or amount."},
		{Icon: "plug", Title: "API and webhooks for shops", Text: "Every merchant can connect an online shop. Webhooks are signed, repeated after a failure and listed in a delivery log."},
	},
	FAQ: []platform.QA{
		{Q: "Who is it for?", A: "For courier companies with one to a few dozen hubs that deliver for online shops and collect cash on delivery. Shops can sign in too, and see only their own parcels and money."},
		{Q: "Do riders need an app?", A: "No. They open the website on any phone with a browser. It needs a connection while a result is saved."},
		{Q: "How does the delivery code work?", A: "Every parcel has a four-digit code. The shop sees it and sends it to the customer. If the shop asks for it, the rider can only finish the delivery with that code. After five wrong tries the hub has to help."},
		{Q: "Does it send SMS or move money through bKash?", A: "No. It has no contract with an SMS gateway or a payment provider. You send payouts as you do today and enter the transaction ID. Shops can react to webhooks and send their own messages."},
		{Q: "Which scanner do I need?", A: "Any USB or Bluetooth scanner that types like a keyboard and ends with Enter. You can also type the code."},
		{Q: "Can a rider change a result later?", A: "No. A manager can take back a wrong result as long as the run sheet is open. The correction stays visible in the timeline and in the ledger."},
		{Q: "What happens with a partial delivery?", A: "The rider enters the cash and what comes back. The returned goods get a tracking code of their own and travel back without another fee."},
	},
	Plans: []platform.Plan{
		{Key: "free", Name: "Bicycle", Blurb: "To try it with a few shops.", Limits: map[string]int64{"parcels": 200, "seats": 4}, Perks: []string{"200 parcels a month", "4 people on the team", "Unlimited merchants"}},
		{Key: "van", Name: "Van", Blurb: "For a courier with daily runs.", Price: 250000, Limits: map[string]int64{"parcels": 5000, "seats": 25}, Perks: []string{"5,000 parcels a month", "25 people on the team", "Unlimited merchants"}},
		{Key: "depot", Name: "Depot", Blurb: "For several cities.", Price: 800000, Limits: map[string]int64{"parcels": -1, "seats": -1}, Perks: []string{"Unlimited parcels", "Unlimited team", "Unlimited merchants"}},
	},
	Nav: []platform.NavItem{
		{Href: "/app/scan", Label: "Scan", Icon: "code", Min: "manager"}, {Href: "/app/parcels", Label: "Parcels", Icon: "bag", Min: "manager"}, {Href: "/app/pickups", Label: "Pickups", Icon: "home", Min: "manager"}, {Href: "/app/dispatch", Label: "Dispatch", Icon: "car", Min: "manager"}, {Href: "/app/runs", Label: "Run sheets", Icon: "list", Min: "manager"}, {Href: "/app/bags", Label: "Transfer bags", Icon: "layers", Min: "manager"}, {Href: "/app/returns", Label: "Returns", Icon: "out", Min: "manager"},
		{Href: "/app/cash", Label: "Cash book", Icon: "card", Min: "manager"}, {Href: "/app/payouts", Label: "Payouts", Icon: "check", Min: "manager"}, {Href: "/app/ledger", Label: "Ledger", Icon: "book", Min: "owner"}, {Href: "/app/reports", Label: "Reports", Icon: "chart", Min: "manager"},
		{Href: "/app/merchants", Label: "Merchants", Icon: "users", Min: "manager"}, {Href: "/app/people", Label: "Riders and staff", Icon: "users", Min: "manager"}, {Href: "/app/rates", Label: "Rates and rules", Icon: "file", Min: "manager"}, {Href: "/app/hubs", Label: "Hubs", Icon: "home", Min: "manager"}, {Href: "/app/zones", Label: "Zones", Icon: "globe", Min: "manager"}, {Href: "/app/reasons", Label: "Reasons", Icon: "chat", Min: "manager"},
		{Href: "/app/book", Label: "Book a parcel", Icon: "file", Min: "viewer", Only: "viewer"}, {Href: "/app/import", Label: "Import CSV", Icon: "layers", Min: "viewer", Only: "viewer"}, {Href: "/app/parcels", Label: "My parcels", Icon: "bag", Min: "viewer", Only: "viewer"}, {Href: "/app/pickups", Label: "Pickups", Icon: "car", Min: "viewer", Only: "viewer"}, {Href: "/app/returns", Label: "Returns", Icon: "out", Min: "viewer", Only: "viewer"}, {Href: "/app/payouts", Label: "My money", Icon: "card", Min: "viewer", Only: "viewer"}, {Href: "/app/shop", Label: "My shop", Icon: "home", Min: "viewer", Only: "viewer"}, {Href: "/app/webhook", Label: "Webhook", Icon: "plug", Min: "viewer", Only: "viewer"}, {Href: "/app/api-keys", Label: "API keys", Icon: "key", Min: "viewer", Only: "viewer"},
	},
	Metrics: map[string]string{"parcels": "parcels"},
	Roles:   map[string]string{"owner": "Owner", "manager": "Hub manager", "editor": "Rider", "viewer": "Merchant"},
	RoleInfo: []platform.QA{
		{Q: "Owner", A: "Everything, including rates, hubs, approving and paying statements, adjustments and the ledger."},
		{Q: "Hub manager", A: "Merchants, booking, pickups, scanning, bags, dispatch, cash handover, returns, statements up to approval, reports. With a hub set under Riders and staff, scanning, dispatch and cash work only there."},
		{Q: "Rider", A: "Only their own open run sheet and pickups, on the phone."},
		{Q: "Merchant", A: "Only their own parcels, booking, labels, returns, statements, webhook and API keys. Invite merchants from their own page, so that the login is connected with the shop."},
	},
	Privacy: []platform.QA{
		{Q: "Customers of merchants", A: "For each parcel the courier company stores the name, phone number and address of the customer, who received it, and a photo if the rider takes one. Location data hidden in a photo is removed. The public tracking page shows none of this."},
		{Q: "Who sees it", A: "The courier company, the merchant who sent the parcel, and the rider while the parcel is on the open run sheet."},
	},
	Post: platform.Post{Title: "Count the cash before the rider leaves", Summary: "Five minutes at the counter save an evening of phone calls.",
		Body: "Most quarrels about cash on delivery start with a sentence like this: I gave it to you yesterday. Nobody counted, nobody wrote it down, and now two honest people remember two different amounts.\n\nMake the handover a fixed step. The run sheet says how much the rider has collected. The rider puts the notes on the counter, sorted by value. The cashier counts them while the rider watches, and enters the number of notes. If something is missing, both write down why, on the same day.\n\nThe merchant should be paid from money that has arrived, not from money that is on the way. That is why a parcel in Dakkhata becomes payable only after the cash of its run sheet was counted."},
	About:     []string{"Dak is the post, khata is the book in which a shop writes who owes what. A courier needs both: it moves parcels in one direction and money in the other.", "Dakkhata is made for small courier companies in Bangladesh that have outgrown the notebook and the spreadsheet. It keeps the parcel and its cash together, from the first scan to the payout."},
	DocsIntro: "Book parcels, get prices, follow deliveries and read payouts from your own shop.",
}
