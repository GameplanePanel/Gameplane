# CloudNativePG versions

The chart version CI installs passes on a line that names the chart:

helm upgrade --install cnpg cloudnative-pg --repo https://cloudnative-pg.github.io/charts --version 0.30.0

The project tests with CloudNativePG 1.31.0. CloudNativePG 1.30 or newer is supported.
