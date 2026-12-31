# Put the API on Cloud Run and connect it to CX Agent Studio

You run one script in Google Cloud, then add the API to your agent as a tool. Allow about 30 minutes, much of it waiting for the database.

**Cost:** the database runs all the time. The smallest size is listed at about $8 a month in us-central1, plus storage and backups. Cloud Run costs little or nothing at low traffic. Check [Cloud SQL pricing](https://cloud.google.com/sql/pricing) for your region.

## Part 1: Put the API on Cloud Run

1. Open the [Google Cloud console](https://console.cloud.google.com) and choose the project your agent is in, or create one. You need the Owner role on it, and billing turned on. Copy the **project ID**, which can differ from the project's name.
2. Open [CX Agent Studio](https://ces.cloud.google.com) once in that same project, and create your agent app if you don't have one. This creates the Google account that will read your agent key.
3. Open [Cloud Shell](https://shell.cloud.google.com), a terminal in your browser. Nothing needs installing.
4. In Cloud Shell, open the three-dot **More** menu, choose **Upload**, and pick `FoodOrdering-cloud-run.zip`.
5. Unpack it:

   ```sh
   unzip FoodOrdering-cloud-run.zip
   cd FoodOrdering
   ```

6. Run the setup with your own email and project ID. If asked, click **Authorize**.

   ```sh
   ADMIN_EMAIL=you@example.com SAMPLE_DATA=1 ./deploy/cloud-run.sh YOUR_PROJECT_ID
   ```

   `SAMPLE_DATA=1` adds two sample restaurants, so the agent has something to order. Leave it out if you don't want them. To use another region, add it at the end, such as `asia-south1`.

7. When it finishes, it prints the **API address**, the **CX tool schema** file and the **Agent key secret**. Keep these for Part 2.

If it stops partway, or Cloud Shell disconnects, run the same command again. It carries on from what already exists.

## Part 2: Connect your agent

Google changes these screens often, so a label may differ slightly from what is written here.

1. In Cloud Shell, run `cat cx-agent-tool.json` and copy all of the output. It describes six tools and already contains your API address.
2. In [CX Agent Studio](https://ces.cloud.google.com), open your agent app. Click the **tools** icon on the right side, then **+**, and choose **OpenAPI**.
3. Name it `food_ordering` and paste the schema.
4. For authentication choose **API key**, and fill in:

   | Field | Value |
   | --- | --- |
   | Key name | `X-API-Key` |
   | Location | Header |
   | Secret version | The **Agent key secret** line from the script, such as `projects/my-project/secrets/food-agent-api-key/versions/1` |

5. Create the tool. Then hover over your agent, click **Add tool**, and add the food ordering tools.
6. Open the agent's instructions and paste in [`cx-agent-instructions.txt`](cx-agent-instructions.txt). Where it names a tool, such as `quoteOrder`, replace the name with a reference to that tool, written `{@TOOL: tool_name}` with the name your tool list shows.
7. Click **Preview agent** and try: "I want two masala dosas from Dosa House."

The tools are:

| Tool | What it does |
| --- | --- |
| `searchRestaurants`, `getMenu` | Find food |
| `quoteOrder` | Works out the total. Places nothing |
| `placeOrder` | Orders what was quoted. Repeating it never makes a second order |
| `lookupOrder` | Order status, only with the matching phone number |
| `askFaq` | Answers from your saved FAQs |

## Part 3: Add your own restaurant

In Cloud Shell, sign in as the admin:

```sh
PROJECT=YOUR_PROJECT_ID
API=https://YOUR-API-ADDRESS
PASSWORD=$(gcloud secrets versions access latest --secret=food-admin-password --project=$PROJECT)
TOKEN=$(curl -s $API/v1/auth/login -d "{\"email\":\"you@example.com\",\"password\":\"$PASSWORD\"}" | jq -r .token)
```

Create the restaurant, then add dishes using the `id` it returns. Prices are in cents, and `tax_rate_bps` 825 means 8.25%.

```sh
curl $API/v1/restaurants -H "Authorization: Bearer $TOKEN" \
  -d '{"name":"My Restaurant","cuisine":"Indian","address":"1 Main St","delivery_fee_cents":300,"tax_rate_bps":825,"is_open":true}'
curl $API/v1/restaurants/ID/menu -H "Authorization: Bearer $TOKEN" \
  -d '{"name":"Masala Dosa","price_cents":1099,"category":"Mains"}'
```

See new orders with `curl $API/v1/orders -H "Authorization: Bearer $TOKEN"`.

## If something goes wrong

| What you see | What to do |
| --- | --- |
| The script says billing is not enabled | Turn on [billing](https://console.cloud.google.com/billing) for the project, then run it again |
| `PERMISSION_DENIED` during the build | New permissions can take a few minutes. Wait, then run it again |
| The script says CX Agent Studio is not set up yet | Do step 2 of Part 1, then run it again |
| The agent's tool calls return 401 | The key name must be exactly `X-API-Key`, sent in the header |
| The deploy fails on `allUsers` or allowing public access | Your organization blocks public services. Its admin has to allow it |
| Anything else | `gcloud run services logs read food-ordering-api --region=us-central1 --project=YOUR_PROJECT_ID` |

## Update or remove it

To deploy new code, run the same script from the new code.

To remove everything and stop the charges (this deletes all orders for good):

```sh
gcloud run services delete food-ordering-api --region=us-central1 --project=YOUR_PROJECT_ID
gcloud sql instances patch food-ordering-db --no-deletion-protection --project=YOUR_PROJECT_ID
gcloud sql instances delete food-ordering-db --project=YOUR_PROJECT_ID
```
