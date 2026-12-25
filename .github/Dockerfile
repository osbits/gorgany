# Minimal image with git and ssh client
FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e

RUN apk add --no-cache git openssh-client bash perl

# Create workspace and ssh dirs
RUN mkdir -p /workspace /root/.ssh /ssh
WORKDIR /workspace

# The host keys GitHub publishes at https://api.github.com/meta. A host with any other key is refused:
# this container pushes with the deploy key. If GitHub changes its keys, compare the new ones with
# https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/githubs-ssh-key-fingerprints
COPY known_hosts /etc/ssh/ssh_known_hosts

# Copy entrypoint
COPY entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod +x /usr/local/bin/entrypoint.sh

ENV GIT_SSH_COMMAND="ssh -i /ssh/id_osbits -o IdentitiesOnly=yes -o StrictHostKeyChecking=yes"

ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
