# Cozychat

AI chat frontend. Mostly just a platform for me to experiment with stuff and
tailor the experience to what I really want.

Building:

- `make` - build the application as a single binary (`build/cozychat`)
- `make dev` - build the application in dev mode, in which the UI is run
  separately by Vite so that hot reload takes effect

Add a configuration file in `~/.config/cozychat/config.yaml`:

```yaml
provider:
  url: http://your-llama-swap.local:8080
  key: XXXXXX                                    # optional
  default-model: your-favorite-model             # optional; may instead be an object: {id: your-favorite-model, preserve-reasoning: false} (preserve-reasoning defaults to true)
  default-image-model: your-favorite-image-model # optional
  max-concurrency: 10                            # optional (default 10)
```

Since the application is built around my local setup, it assumes that
[llama-swap](https://github.com/mostlygeek/llama-swap) is used to coordinate
access to the models.

`max-concurrency` controls how many active requests may be running against
the server at once. Requests which would exceed this limit block until a slot
becomes available: this can be used to avoid errors if your upstream would
otherwise return errors in this case.
