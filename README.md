<p align="center"><img src="web/static/icon.svg" width="88" alt="Dakkhata icon"></p>

<h1 align="center">Dakkhata: courier management software with COD tracking</h1>

<p align="center">Self-hosted parcel tracking, rider run sheets, cash on delivery and merchant payouts for small courier companies in Bangladesh. One Go program, one SQLite file.</p>

<p align="center"><img src="docs/screenshots/dashboard.jpg" alt="Courier control room with parcels by state, riders out, late parcels and money owed to merchants" width="900"></p>

## What it does

A courier moves parcels in one direction and money in the other. Dakkhata keeps both together: every parcel has a timeline, and every taka of cash on delivery has a place in a double-entry ledger, from the rider's pocket to the hub cash box to the merchant.

- Shops book parcels on a form, with a CSV file or through an API, and see their own balance.
- Hubs scan parcels in, pack transfer bags, and find out what did not arrive.
- Riders work from a phone screen in English and Bangla, one stop at a time.
- The hub counts the cash at the end of the day. A shortage or excess is written down with a name and a reason.
- The owner approves merchant statements. A parcel can be paid out once and never twice.
- Customers follow a parcel on a public page that shows no personal data.

## Screenshots

| Public home page | Parcel with its timeline |
|---|---|
| <img src="docs/screenshots/home.jpg" alt="Home page of the courier management software with a sample parcel label"> | <img src="docs/screenshots/parcel.jpg" alt="Parcel details with waybill, charges, proof of delivery and timeline"> |

| Booking with a live price | Scan screen for USB scanners |
|---|---|
| <img src="docs/screenshots/booking.jpg" alt="Parcel booking form with delivery fee, COD fee and the amount the merchant receives"> | <img src="docs/screenshots/scan.jpg" alt="Barcode scan screen that says in large letters where a parcel goes next"> |

| Transfer bag and manifest | Dispatch by zone |
|---|---|
| <img src="docs/screenshots/transfer-bag.jpg" alt="Transfer bag manifest between two courier hubs with parcels to scan out"> | <img src="docs/screenshots/dispatch.jpg" alt="Dispatch desk with parcels by zone and the cash a rider has to collect"> |

| Cash handover at the end of the day | Merchant payout statement |
|---|---|
| <img src="docs/screenshots/cash-handover.jpg" alt="Rider cash handover with counted notes and the difference to the run sheet"> | <img src="docs/screenshots/merchant-payout.jpg" alt="COD payout statement for a merchant with fees for every parcel"> |

| Delivery reports | Public tracking in English and Bangla |
|---|---|
| <img src="docs/screenshots/reports.jpg" alt="Delivery success report by day and zone"> | <img src="docs/screenshots/tracking.jpg" alt="Public parcel tracking page in English and Bangla"> |

<p align="center"><img src="docs/screenshots/rider-phone.jpg" alt="Rider screen on a phone with call, map, cash to collect and delivery result" width="320"></p>

## From booking to payout

1. **Book.** The server finds the price on the rate card of the merchant: route (inside the city, suburb, outside), weight steps, COD fee in percent. The parcel gets a tracking code with a check digit.
2. **Label.** Print A6, or four or eight labels on A4, with a Code 128 barcode and a QR code. Both are drawn in Go.
3. **Pick up.** The shop asks for a pickup, a manager assigns a rider, the rider ticks what was handed over.
4. **Sort.** One scan receives a parcel and says `DELIVER` or the hub whose bag it belongs in.
5. **Transfer.** Bags travel with a manifest and a seal number. Whatever is not scanned out at the other end is marked missing.
6. **Deliver.** The run sheet lists the parcels of a rider by area with the cash to collect. The result is delivered, in part, another day, or refused with a reason. An optional code from the customer and a photo serve as proof. A double tap is counted once.
7. **Hand over.** The cashier counts the notes. The run sheet closes when all cash and all undelivered parcels are accounted for.
8. **Pay.** COD minus fees becomes ready for a statement. A manager prepares it, the owner approves it, sends the money and enters the reference.
9. **Return.** Refused parcels, and those that used up their attempts, travel back to the shop, which signs a return note and pays the return fee.

## Modules

| Module | What is in it |
|---|---|
| Merchants | Profile, pickup addresses, own rate card, payout account, balance, logins, adjustments |
| Booking | Form with live price, CSV import with a preview and an error for each wrong line, REST API |
| Parcels | State machine, timeline, search and filters, labels, corrections, CSV export |
| Pickups | Requests by shops, assignment to riders, collection on the phone |
| Hubs and bags | Scan screen, transfer bags, printable manifests, missing parcels |
| Dispatch and run sheets | Parcels by zone, printable sheets, progress, results |
| Rider screen | Call and map links, results, delivery code, photo, cash in hand |
| Returns | Shelf by merchant, handover, printable return note |
| Cash | Handover by notes, shortage and excess, cash book for each hub, expenses, deposits |
| Payouts and ledger | Statements, approval, payment reference, print and CSV, trial balance, journal |
| Reports | Success by zone, rider and merchant, return reasons, time to deliver, COD outstanding by age, CSV |
| Tracking and webhooks | Public page, signed webhooks with five retries and a delivery log |

## Roles

| Role | Can do |
|---|---|
| Owner | Everything, including rates, hubs, approval and payment of statements, adjustments, ledger, billing |
| Hub manager | Merchants, booking, pickups, scanning, bags, dispatch, cash handover, returns, preparing statements, reports. Can be limited to one hub |
| Rider | Only their own open run sheet and pickups |
| Merchant | Only their own parcels, booking, labels, returns, statements, webhook and API keys |

The same rules apply to pages, CSV files, the API and live updates.

## Public pages and business features

Home, features, pricing, about, questions, documentation, blog, contact, terms, privacy, status and parcel tracking. Behind them: registration, password reset, team invitations, plans with limits, invoices, Stripe Checkout, support tickets, notifications, an activity log and an administration area for whoever hosts the service. The three plans count parcels per month and people on the team. Merchant logins are not counted.

## Live updates

The control room, run sheets, bags, pickups, the merchant home page and the rider screen follow changes over Server-Sent Events, without a reload. Staff receive events of their company, a merchant only those of their own shop, a rider only those of their own run.

## API

Create a key under **API keys**. A key made by a merchant reaches only that merchant's parcels. Amounts are in taka.

```sh
curl -X POST http://localhost:8080/api/v1/parcels \
  -H "Authorization: Bearer $API_KEY" -H "Idempotency-Key: order-1001" \
  -d '{"name": "Rina Sultana", "phone": "01712345678", "address": "House 12, Road 3",
       "area": "Mirpur", "weight": 0.5, "cod": 1250, "order_number": "ORD-1001"}'
```

Prices, areas, pickup addresses, parcel lists, cancellation, balance and payouts are described at `/docs`, together with the webhook signature.

## Quick start

You need Go 1.27 or newer.

```sh
git clone https://github.com/imranbru99/courier-cod-tracker-source-code.git
cd courier-cod-tracker-source-code
go run . -demo
```

Open http://localhost:8080. The first start takes a few seconds, because it plays about three weeks of sample deliveries. All names, shops and numbers in the sample are invented.

| Login | Role |
|---|---|
| `owner@demo.test` | Owner |
| `manager@demo.test` | Hub manager |
| `editor@demo.test` | Rider, best on a phone |
| `viewer@demo.test` | Merchant |
| `admin@demo.test` | Platform administrator |

The password is shown on the sign-in page while the demo runs.

## Production

```sh
cp .env.example .env   # set BASE_URL, ADMIN_EMAIL and ADMIN_PASSWORD
docker compose up -d --build
```

Or build one file with `go build -o dakkhata .` and run it without `-demo`. Put a reverse proxy with HTTPS in front, pass the host name on, switch response buffering off for `/app/live`, and set `TRUST_PROXY=true`. The database and the delivery photos are in `DATA_DIR`: back up that folder.

Start with hubs and zones, then rates, then merchants, then invite riders under Team.

## Technology

Go, `net/http`, `html/template`, SQLite through a driver written in Go, plain CSS and a little JavaScript. No Node.js, no build step, no external service needed.

```
main.go               start, configuration
internal/app/         the courier product
  money.go            rate cards, ledger
  parcels.go          states, booking, labels
  codes.go, qr.go     check digit, barcode, QR code
  hubs.go             scanning, transfer bags
  runs.go, rider.go   dispatch, handover, rider screen
  cash.go             returns, cash book, payouts
  api.go, hooks.go    API, webhooks
internal/platform/    accounts, roles, billing, support, administration
web/templates/        pages
web/static/           styles, scripts, icon
docs/screenshots/
```

Money is stored as whole paisa, weights as grams.

## Tests

```sh
go test ./...
```

They cover the price calculation, check digit, barcode and QR code (read back by a separate decoder in the test), allowed state changes, attempt limit, delivery code, double taps, missing parcels, cash handover, simultaneous payouts, the balance of the ledger, CSV import, roles, separation of companies and merchants, the public page and signed webhooks.

## Known limits

- Not tested: the Docker image, Stripe with a real account, a real mail server, a physical scanner and printer.
- It sends no SMS and moves no money. Payouts are sent by hand and recorded with their reference. Webhooks can start messages from the shop's own system.
- The rider screen needs a connection while a result is saved. There is no offline mode and no GPS tracking.
- One SQLite database on one server. Several servers at once are not supported.
- The interface is in English. The rider screen and the tracking page also carry Bangla.
- The delivery fee is charged by route and weight. Parcel size is not part of the price.

## License

MIT, see [LICENSE](LICENSE).

## 🤝 Let's Connect & Collaborate

I am open to **Senior Remote Full-Stack Roles**, **AI Platform Architecture Contracts**, and **Enterprise Technical Advisory**.

- **Timezone:** UTC+6 (Dhaka / Rangpur, Bangladesh) — Flexible overlap with US, UK, and European business hours.
- **Delivery Mode:** Async-ready, Slack, Discord, Jira, GitHub, and production-first accountability.

| Channel | Address / Handle | Quick Action |
| --- | --- | --- |
| 🌐 **Primary Portfolio** | [imrandev.bd](https://imrandev.bd) | [Visit Site ↗](https://imrandev.bd) |
| 📝 **Contact Page** | [imrandev.bd/contact](https://imrandev.bd/contact) | [Start a Project ↗](https://imrandev.bd/contact) |
| 📦 **Packagist Packages** | [packagist.org/packages/imrandevbd/](https://packagist.org/packages/imrandevbd/) | [View Packages ↗](https://packagist.org/packages/imrandevbd/) |
| 💼 **LinkedIn Profile** | [linkedin.com/in/imranbru99](https://www.linkedin.com/in/imranbru99) | [Connect ↗](https://www.linkedin.com/in/imranbru99) |
| 🐙 **GitHub Profile** | [github.com/imranbru99](https://github.com/imranbru99) | [Follow ↗](https://github.com/imranbru99) |
| 💬 **WhatsApp Direct** | +880 1576-918420 | [Chat Now ↗](https://wa.me/8801576918420) |
| 📧 **Direct Email** | me@imrandev.bd | [Send Email ↗](mailto:me@imrandev.bd) |
| 🐦 **X (Twitter)** | [@imrandev_bd](https://x.com/imrandev_bd) | [Follow ↗](https://x.com/imrandev_bd) |
| 📺 **YouTube Tech** | [@ImranDevBD](https://www.youtube.com/@ImranDevBD) | [Subscribe ↗](https://www.youtube.com/@ImranDevBD) |
