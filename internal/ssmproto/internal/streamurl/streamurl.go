// Copyright 2018 Amazon.com, Inc. or its affiliates. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License"). You may not
// use this file except in compliance with the License. A copy of the
// License is located at
//
// http://aws.amazon.com/apache2.0/
//
// or in the "license" file accompanying this file. This file is distributed
// on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
// either express or implied. See the License for the specific language governing
// permissions and limitations under the License.

// Package streamurl checks that a StartSession StreamUrl points at an AWS
// Session Manager endpoint before PipeWrench connects to it.
//
// Copied from the upstream plugin's sessionmanagerplugin/session/session.go.
// PipeWrench modification: the AWS_SSM_PLUGIN_ADDITIONAL_STREAM_HOSTS
// environment variable is replaced by the additional parameter.
package streamurl

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
)


// isAdditionalTrustedStreamHost reports whether host exactly matches an entry in additionalStreamHostsEnvVar.
func isAdditionalTrustedStreamHost(host string, additional []string) bool {
	for _, entry := range additional {
		entry = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(entry)), ".")
		if entry != "" && entry == host {
			return true
		}
	}
	return false
}

// validateStreamUrl checks that streamUrl is a ws or wss URL on an AWS stream service host.
func Validate(streamUrl string, region string, ssmEndpoint string, additional []string) error {
	if strings.TrimSpace(streamUrl) == "" {
		return errors.New("StreamUrl is empty")
	}
	if strings.TrimSpace(region) == "" {
		return errors.New("client region is empty, cannot validate StreamUrl host")
	}

	parsedUrl, err := url.Parse(streamUrl)
	if err != nil {
		return fmt.Errorf("StreamUrl is not a valid URL: %v", err)
	}
	if !strings.EqualFold(parsedUrl.Scheme, "wss") && !strings.EqualFold(parsedUrl.Scheme, "ws") {
		return fmt.Errorf("StreamUrl has unexpected scheme %q, expected \"wss\" or \"ws\"", parsedUrl.Scheme)
	}
	if parsedUrl.User != nil {
		return errors.New("StreamUrl must not contain userinfo")
	}

	host := strings.TrimSuffix(strings.ToLower(parsedUrl.Hostname()), ".")
	if host == "" {
		return errors.New("StreamUrl has no host")
	}
	region = strings.ToLower(region)

	if isAdditionalTrustedStreamHost(host, additional) {
		return nil
	}
	for _, suffix := range trustedDnsSuffixes(region, ssmEndpoint) {
		if suffix != "" && strings.HasSuffix(host, "."+suffix) &&
			hasStreamServiceShape(strings.TrimSuffix(host, "."+suffix)) {
			return nil
		}
	}
	return fmt.Errorf("StreamUrl host %q is not a recognized AWS stream endpoint", host)
}

// streamServiceLabelKeywords lists substrings, one of which the service label must contain.
var streamServiceLabelKeywords = []string{"ssmmessages", "fips", "mgs", "gamma", "beta"}

// streamRegionLabel matches a region name such as "us-east-1" or a three-letter code such as "iad".
var streamRegionLabel = regexp.MustCompile(`^([a-z]{2,4}(-[a-z]+)+-[0-9]+|[a-z]{3})$`)

// hasStreamServiceShape reports whether prefix is "<service>.<region>" or "<vpce-id>.<service>.<region>.vpce".
func hasStreamServiceShape(prefix string) bool {
	labels := strings.Split(prefix, ".")
	var service, region string
	switch {
	case len(labels) == 2:
		service, region = labels[0], labels[1]
	case len(labels) == 4 && strings.HasPrefix(labels[0], "vpce-") && labels[3] == "vpce":
		service, region = labels[1], labels[2]
	default:
		return false
	}
	if !streamRegionLabel.MatchString(region) {
		return false
	}
	for _, keyword := range streamServiceLabelKeywords {
		if strings.Contains(service, keyword) {
			return true
		}
	}
	return false
}

// amazonDnsSuffix is trusted for StreamUrl hosts in every region.
const amazonDnsSuffix = "amazon.com"

// trustedDnsSuffixes returns the DNS suffixes a StreamUrl host may end with.
func trustedDnsSuffixes(region, ssmEndpoint string) []string {
	suffixes := []string{resolvedSsmDnsSuffix(region, false), resolvedSsmDnsSuffix(region, true), amazonDnsSuffix}
	if s := dnsSuffixFromSsmEndpoint(ssmEndpoint, region); s != "" {
		suffixes = append(suffixes, s)
	}
	return suffixes
}

// resolvedSsmDnsSuffix returns the DNS suffix of the SDK-resolved ssm endpoint for region, or "".
func resolvedSsmDnsSuffix(region string, dualStack bool) string {
	endpoint, err := ssm.NewDefaultEndpointResolverV2().ResolveEndpoint(context.Background(),
		ssm.EndpointParameters{Region: aws.String(region), UseDualStack: aws.Bool(dualStack)})
	if err != nil {
		return ""
	}
	return dnsSuffixFromHost(endpoint.URI.Hostname(), region)
}

// dnsSuffixFromSsmEndpoint returns the DNS suffix of an ssm endpoint URL, or "".
func dnsSuffixFromSsmEndpoint(ssmEndpoint string, region string) string {
	if strings.TrimSpace(ssmEndpoint) == "" {
		return ""
	}
	host := ssmEndpoint
	if parsed, err := url.Parse(ssmEndpoint); err == nil && parsed.Host != "" {
		host = parsed.Hostname()
	}
	return dnsSuffixFromHost(host, region)
}

// dnsSuffixFromHost strips the ssm[-fips] and region labels from an ssm host, leaving the DNS suffix.
func dnsSuffixFromHost(host, region string) string {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	for _, servicePrefix := range []string{"ssm-fips.", "ssm."} {
		if strings.HasPrefix(host, servicePrefix) {
			host = host[len(servicePrefix):]
			break
		}
	}
	host = strings.TrimPrefix(host, strings.ToLower(region)+".")
	if host == "" || strings.ContainsAny(host, "/:@") {
		return ""
	}
	return host
}

