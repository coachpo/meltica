# Meltica

Meltica runs JavaScript trading strategies against exchange data. The gateway owns execution and the operator UI controls it over HTTP.

## Units

- [Gateway](backend/README.md)
- [Operator UI](frontend/README.md)
- [Strategy registry](strategy/README.md)

## Local setup

Start the gateway with an isolated PostgreSQL database before starting the UI. Follow [operations](docs/operations.md) for registry selection and recovery. The [architecture](ARCHITECTURE.md) links the shared contracts and decisions; [contributing](CONTRIBUTING.md) covers coordinated changes and verification. See the [changelog](CHANGELOG.md) for user-visible changes.
